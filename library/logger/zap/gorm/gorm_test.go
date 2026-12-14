package gorm

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	lc "github.com/air-go/rpc/library/context"
	"github.com/air-go/rpc/library/dbstage"
	"github.com/air-go/rpc/library/logger"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	gormLogger "gorm.io/gorm/logger"
)

func TestNewGorm(t *testing.T) {
	convey.Convey("TestNewGorm", t, func() {
		convey.Convey("success", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)
		})
	})
}

func TestGormLogger_LogMode(t *testing.T) {
	convey.Convey("TestGormLogger_LogMode", t, func() {
		convey.Convey("success", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			assert.Equal(t, &GormLogger{
				Logger:                    l.Logger,
				SlowThreshold:             l.SlowThreshold,
				LogLevel:                  gormLogger.Info,
				SkipCallerLookup:          l.SkipCallerLookup,
				IgnoreRecordNotFoundError: l.IgnoreRecordNotFoundError,
			}, l.LogMode(gormLogger.Info))
		})
	})
}

func TestGormLoggerWrite(t *testing.T) {
	ctx := logger.InitFieldsContainer(context.Background())
	convey.Convey("TestGormLoggerWrite", t, func() {
		convey.Convey("Info", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Info(ctx, "msg")
		})
		convey.Convey("Warn", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Warn(ctx, "msg")
		})
		convey.Convey("Error", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Error(ctx, "msg")
		})
	})
}

func TestGormLogger_Trace(t *testing.T) {
	ctx := logger.InitFieldsContainer(context.Background())

	fc := func() (string, int64) { return "select * from table;", 0 }
	convey.Convey("TestGormLogger_Trace", t, func() {
		convey.Convey("l.LogLevel <= gormLogger.Silent", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Trace(ctx, time.Now(), fc, nil)
		})
		convey.Convey("error log", func() {
			l, err := NewGorm(&GormConfig{
				Level:                     2,
				IgnoreRecordNotFoundError: true,
			})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Trace(ctx, time.Now(), fc, errors.New("error"))
		})
		convey.Convey("slow log", func() {
			l, err := NewGorm(&GormConfig{
				Level:                     2,
				IgnoreRecordNotFoundError: true,
				SlowThreshold:             1,
			})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Trace(ctx, time.Now().Add(-time.Second), fc, nil)
		})
		convey.Convey("info log", func() {
			l, err := NewGorm(&GormConfig{
				Level:                     2,
				IgnoreRecordNotFoundError: true,
				SlowThreshold:             0,
			})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			l.Trace(ctx, time.Now(), fc, nil)
		})
	})
}

func TestGormLogger_logger(t *testing.T) {
	convey.Convey("TestGormLogger_logger", t, func() {
		convey.Convey("caller file contains gorm.io", func() {
			l, err := NewGorm(&GormConfig{})
			assert.Nil(t, err)
			assert.NotNil(t, l)

			zl := l.logger()
			assert.NotEmpty(t, zl)
		})
	})
}

// newObservedLogger 返回输出到内存的 GormLogger，便于断言日志字段
func newObservedLogger(t *testing.T, config *GormConfig) (*GormLogger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.InfoLevel)
	l, err := NewGorm(config)
	assert.Nil(t, err)
	l.Logger = zap.New(core)
	return l, logs
}

func TestGormLogger_TraceStage(t *testing.T) {
	ctx := lc.WithDBStats(logger.InitFieldsContainer(context.Background()), &dbstage.Stats{
		ServerIP:   "127.0.0.1",
		ServerPort: "3306",
		Prepare:    1500 * time.Microsecond,
		Execute:    2 * time.Millisecond,
		After:      time.Millisecond,
		Pool: sql.DBStats{
			MaxOpenConnections: 100,
			OpenConnections:    10,
			InUse:              8,
			Idle:               2,
		},
	})
	fc := func() (string, int64) { return "select * from table where id = 1", 1 }

	convey.Convey("TestGormLogger_TraceStage", t, func() {
		convey.Convey("stage fields", func() {
			l, logs := newObservedLogger(t, &GormConfig{Level: 4})

			l.Trace(ctx, time.Now(), fc, nil)

			entries := logs.All()
			assert.Len(t, entries, 1)
			f := entries[0].ContextMap()
			assert.Equal(t, "127.0.0.1", f[logger.ServerIP])
			assert.Equal(t, "3306", f[logger.ServerPort])
		assert.InDelta(t, 1.5, f[logger.PrepareCost], 1e-9)
		assert.InDelta(t, 2.0, f[logger.ExecCost], 1e-9)
		assert.InDelta(t, 1.0, f[logger.AfterCost], 1e-9)
		assert.Equal(t, int64(100), f[logger.PoolMaxOpen])
		assert.Equal(t, int64(8), f[logger.PoolInUse])
		})

		convey.Convey("slow sql", func() {
			l, logs := newObservedLogger(t, &GormConfig{Level: 3, SlowThreshold: 100})

			l.Trace(ctx, time.Now().Add(-time.Second), fc, nil)

			entries := logs.All()
			assert.Len(t, entries, 1)
			assert.Equal(t, "slow sql", entries[0].Message)
			assert.Equal(t, true, entries[0].ContextMap()[logger.Slow])
			assert.Equal(t, int64(100), entries[0].ContextMap()[logger.SlowThreshold])
		})

		convey.Convey("no stage", func() {
			l, logs := newObservedLogger(t, &GormConfig{Level: 4})

			l.Trace(logger.InitFieldsContainer(context.Background()), time.Now(), fc, nil)

			assert.NotContains(t, logs.All()[0].ContextMap(), logger.ServerIP)
		})

		convey.Convey("fc is not called when nothing to log", func() {
			l, logs := newObservedLogger(t, &GormConfig{Level: 2})

			called := false
			l.Trace(ctx, time.Now(), func() (string, int64) {
				called = true
				return "select 1", 1
			}, nil)

			assert.False(t, called)
			assert.Len(t, logs.All(), 0)
		})
	})
}

func TestGormLogger_forward(t *testing.T) {
	convey.Convey("TestGormLogger_forward", t, func() {
		convey.Convey("forward gorm internal logs by level", func() {
			ctx := logger.InitFieldsContainer(context.Background())
			l, logs := newObservedLogger(t, &GormConfig{Level: 4})

			l.Info(ctx, "info %s", "a")
			l.Warn(ctx, "warn %s", "a")
			l.Error(ctx, "error %s", "a")

			messages := []string{}
			for _, entry := range logs.All() {
				messages = append(messages, entry.Message)
			}
			assert.Equal(t, []string{"info a", "warn a", "error a"}, messages)
		})

		convey.Convey("below log level", func() {
			ctx := logger.InitFieldsContainer(context.Background())
			l, logs := newObservedLogger(t, &GormConfig{Level: 2})

			l.Info(ctx, "info")
			l.Warn(ctx, "warn")

			assert.Len(t, logs.All(), 0)
		})
	})
}
