package gorm

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gorm.io/gorm"
	gormLogger "gorm.io/gorm/logger"

	"github.com/air-go/rpc/library/app"
	lc "github.com/air-go/rpc/library/context"
	"github.com/air-go/rpc/library/dbstage"
	"github.com/air-go/rpc/library/logger"
	zapLogger "github.com/air-go/rpc/library/logger/zap"
)

// GormConfig is used to parse configuration file
// logger should be controlled with Options
type GormConfig struct {
	ServiceName               string
	SlowThreshold             int
	InfoFile                  string
	ErrorFile                 string
	Level                     int
	SkipCallerLookup          bool
	IgnoreRecordNotFoundError bool
}

type GormLogger struct {
	*zap.Logger
	config                    *GormConfig
	LogLevel                  gormLogger.LogLevel
	SlowThreshold             time.Duration
	SkipCallerLookup          bool
	IgnoreRecordNotFoundError bool
}

type GormOption func(gl *GormLogger)

var _ gormLogger.Interface = (*GormLogger)(nil)

func NewGorm(config *GormConfig, opts ...GormOption) (gl *GormLogger, err error) {
	gl = &GormLogger{
		config:                    config,
		LogLevel:                  gormLogger.LogLevel(config.Level),
		SlowThreshold:             time.Duration(config.SlowThreshold) * time.Millisecond,
		SkipCallerLookup:          config.SkipCallerLookup,
		IgnoreRecordNotFoundError: config.IgnoreRecordNotFoundError,
	}

	for _, o := range opts {
		o(gl)
	}

	level := zap.InfoLevel.String()
	switch gl.LogLevel {
	case gormLogger.Silent:
		level = zapcore.FatalLevel.String()
	case gormLogger.Error:
		level = zapcore.ErrorLevel.String()
	case gormLogger.Warn:
		level = zapcore.WarnLevel.String()
	case gormLogger.Info:
		level = zapcore.InfoLevel.String()
	}

	infoWriter, errWriter, err := logger.RotateWriter(config.InfoFile, config.ErrorFile)
	if err != nil {
		return
	}

	l, err := zapLogger.NewLogger(
		zapLogger.WithModule(logger.ModuleMySQL),
		zapLogger.WithServiceName(config.ServiceName),
		zapLogger.WithInfoWriter(infoWriter),
		zapLogger.WithErrorWriter(errWriter),
		zapLogger.WithLevel(level),
	)
	if err != nil {
		return
	}
	gl.Logger = l.Logger

	gormLogger.Default = gl

	return
}

func (l *GormLogger) LogMode(level gormLogger.LogLevel) gormLogger.Interface {
	return &GormLogger{
		Logger:                    l.Logger,
		SlowThreshold:             l.SlowThreshold,
		LogLevel:                  level,
		SkipCallerLookup:          l.SkipCallerLookup,
		IgnoreRecordNotFoundError: l.IgnoreRecordNotFoundError,
	}
}

func (l *GormLogger) Info(ctx context.Context, msg string, args ...interface{}) {
	if l.LogLevel >= gormLogger.Info {
		l.logger().Info(fmt.Sprintf(msg, args...))
	}
}

func (l *GormLogger) Warn(ctx context.Context, msg string, args ...interface{}) {
	if l.LogLevel >= gormLogger.Warn {
		l.logger().Warn(fmt.Sprintf(msg, args...))
	}
}

func (l *GormLogger) Error(ctx context.Context, msg string, args ...interface{}) {
	if l.LogLevel >= gormLogger.Error {
		l.logger().Error(fmt.Sprintf(msg, args...))
	}
}

func (l *GormLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.LogLevel <= gormLogger.Silent {
		return
	}

	elapsed := time.Since(begin)

	switch {
	case err != nil && l.LogLevel >= gormLogger.Error && (!l.IgnoreRecordNotFoundError || !errors.Is(err, gorm.ErrRecordNotFound)):
		l.logger().Error(err.Error(), l.traceFields(ctx, fc, elapsed)...)

	case l.SlowThreshold != 0 && elapsed > l.SlowThreshold && l.LogLevel >= gormLogger.Warn:
		l.logger().Warn("slow sql", append(l.traceFields(ctx, fc, elapsed),
			zap.Bool(logger.Slow, true),
			zap.Int64(logger.SlowThreshold, l.SlowThreshold.Milliseconds()),
		)...)

	case l.LogLevel >= gormLogger.Info:
		l.logger().Info("info", l.traceFields(ctx, fc, elapsed)...)
	}
}

// traceFields 仅在需要输出日志时才调用 fc，避免无谓地拼接 SQL 参数
func (l *GormLogger) traceFields(ctx context.Context, fc func() (string, int64), elapsed time.Duration) []zapcore.Field {
	sql, rows := fc()
	sqlSlice := strings.Split(sql, " ")
	api := ""
	if len(sqlSlice) > 1 {
		api = strings.ToUpper(sqlSlice[0])
	}

	f := []zapcore.Field{
		zap.String(logger.LogID, lc.ValueLogID(ctx)),
		zap.String(logger.TraceID, lc.ValueTraceID(ctx)),
		zap.Int64(logger.Cost, elapsed.Milliseconds()),
		zap.String(logger.Request, sql),
		zap.Int64(logger.Response, rows),
		zap.String(logger.API, api),
		zap.Reflect(logger.ClientIP, app.LocalIP()),
		zap.Reflect(logger.ClientPort, app.Port()),
	}

	return append(f, stageFields(ctx)...)
}

// stageFields 展开 dbstage 写入 ctx 的各阶段耗时与连接池状态，未启用 dbstage 时不输出
func stageFields(ctx context.Context) []zapcore.Field {
	stats, ok := lc.ValueDBStats(ctx).(*dbstage.Stats)
	if !ok {
		return nil
	}

	ms := func(d time.Duration) float64 {
		return float64(d) / float64(time.Millisecond)
	}

	return []zapcore.Field{
		zap.String(logger.ServerIP, stats.ServerIP),
		zap.String(logger.ServerPort, stats.ServerPort),
		zap.Float64(logger.PrepareCost, ms(stats.Prepare)),
		zap.Float64(logger.ExecCost, ms(stats.Execute)),
		zap.Float64(logger.AfterCost, ms(stats.After)),
		zap.Int(logger.PoolMaxOpen, stats.Pool.MaxOpenConnections),
		zap.Int(logger.PoolOpen, stats.Pool.OpenConnections),
		zap.Int(logger.PoolInUse, stats.Pool.InUse),
		zap.Int(logger.PoolIdle, stats.Pool.Idle),
	}
}

func (l *GormLogger) logger() *zap.Logger {
	for i := 2; i < 15; i++ {
		_, file, _, ok := runtime.Caller(i)
		switch {
		case !ok:
		case strings.Contains(file, "gorm.io"): // skip gorm source file deep
		case strings.Contains(file, "go-util/orm/orm.go"): // skip gorm util file deep
		default:
			return l.Logger.WithOptions(zap.AddCallerSkip(i - 2))
		}
	}
	return l.Logger
}

func (l *GormLogger) Close() error {
	return l.Logger.Sync()
}
