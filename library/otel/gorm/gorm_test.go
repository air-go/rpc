package gorm

import (
	"context"
	"database/sql"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"go.opentelemetry.io/otel"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.10.0"
	"gorm.io/gorm"

	libraryOtel "github.com/air-go/rpc/library/otel"
	mockGorm "github.com/air-go/rpc/mock/tools/gorm"
)

type TraceTable struct {
	ID uint `gorm:"column:id"`
}

func (TraceTable) TableName() string { return "trace_table" }

// blockedConnPool 阻塞 SQL 执行，便于在执行期间检查 span 状态
type blockedConnPool struct {
	gorm.ConnPool
	started chan struct{}
	release chan struct{}
}

func (p *blockedConnPool) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	close(p.started)
	<-p.release
	return p.ConnPool.ExecContext(ctx, query, args...)
}

func hasSpan[T tracesdk.ReadOnlySpan](spans []T) bool {
	for _, span := range spans {
		if span.Name() == semconv.DBSystemMySQL.Value.AsString() {
			return true
		}
	}
	return false
}

// TestOpentelemetryPlugin_raw span 需要覆盖 SQL 的实际执行
func TestOpentelemetryPlugin_raw(t *testing.T) {
	convey.Convey("TestOpentelemetryPlugin_raw", t, func() {
		recorder := tracetest.NewSpanRecorder()
		otel.SetTracerProvider(tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(recorder)))

		db := mockGorm.NewMemoryDB()
		assert.Nil(t, db.AutoMigrate(&TraceTable{}))
		assert.Nil(t, db.Use(NewOpentelemetryPlugin()))

		pool := &blockedConnPool{
			ConnPool: db.Statement.ConnPool,
			started:  make(chan struct{}),
			release:  make(chan struct{}),
		}
		db.Statement.ConnPool = pool

		ctx, _ := libraryOtel.Tracer("test").Start(context.Background(), "parent")

		// Raw processor 对应 Exec；Raw().Scan() 内部走 Rows()，属于 Row processor
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			//nolint:rowserrcheck
			_ = db.WithContext(ctx).Exec("insert into trace_table (id) values (1)")
			err = db.Error
		}()

		// SQL 正在执行时，span 必须已经开启
		<-pool.started
		started := hasSpan(recorder.Started())
		close(pool.release)
		<-done

		assert.Nil(t, err)
		assert.True(t, started, "span 应在 SQL 开始执行前开启")
		assert.True(t, hasSpan(recorder.Ended()), "SQL 执行结束后 span 应已结束")
	})
}
