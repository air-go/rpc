package orm

import (
	"context"
	"database/sql"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	gormio "gorm.io/gorm"
	gormLogger "gorm.io/gorm/logger"

	"github.com/air-go/rpc/library/dbstage"
	logger "github.com/air-go/rpc/library/logger/zap/gorm"
	"github.com/air-go/rpc/library/opentracing/gorm"
	promGorm "github.com/air-go/rpc/library/prometheus/gorm"
)

func TestNewOrm(t *testing.T) {
	convey.Convey("TestNewOrm", t, func() {
		convey.Convey("success", func() {
			l, _ := logger.NewGorm(&logger.GormConfig{})
			g, err := NewOrm(&Config{Master: &instanceConfig{}, Slave: &instanceConfig{}},
				WithTrace(gorm.GormTrace),
				WithLogger(l))

			assert.Nil(t, g)
			assert.NotNil(t, err)
		})

		convey.Convey("postgres", func() {
			l, _ := logger.NewGorm(&logger.GormConfig{})
			g, err := NewOrm(&Config{Driver: driverPostgres, Master: &instanceConfig{}, Slave: &instanceConfig{}},
				WithTrace(gorm.GormTrace),
				WithLogger(l))

			assert.Nil(t, g)
			assert.NotNil(t, err)
		})

		convey.Convey("proxy", func() {
			l, _ := logger.NewGorm(&logger.GormConfig{})
			g, err := NewOrm(&Config{},
				WithProxy(&instanceConfig{}, &instanceConfig{}),
				WithTrace(gorm.GormTrace),
				WithLogger(l))

			assert.Nil(t, g)
			assert.NotNil(t, err)
		})
	})
}

func TestGetDSN(t *testing.T) {
	convey.Convey("TestGetDSN", t, func() {
		cfg := &instanceConfig{
			Host:     "127.0.0.1",
			Port:     "3306",
			User:     "root",
			Password: "123456",
			DB:       "test",
			Charset:  "utf8mb4",
		}

		convey.Convey("mysql", func() {
			assert.Equal(t, "root:123456@tcp(127.0.0.1:3306)/test?charset=utf8mb4&parseTime=true",
				getMySQLDSN(cfg))
		})

		convey.Convey("mysql with loc", func() {
			c := *cfg
			c.TimeZone = "Asia/Shanghai"
			assert.Equal(t, "root:123456@tcp(127.0.0.1:3306)/test?charset=utf8mb4&parseTime=true&loc=Asia%2FShanghai",
				getMySQLDSN(&c))
		})

		convey.Convey("postgres default", func() {
			assert.Equal(t, "user=root password=123456 host=127.0.0.1 port=3306 dbname=test sslmode=disable TimeZone=Asia/Shanghai",
				getPostgresDSN(cfg))
		})

		convey.Convey("postgres custom", func() {
			c := *cfg
			c.SSLMode = "require"
			c.TimeZone = "UTC"
			assert.Equal(t, "user=root password=123456 host=127.0.0.1 port=3306 dbname=test sslmode=require TimeZone=UTC",
				getPostgresDSN(&c))
		})
	})
}

func TestNewDialector(t *testing.T) {
	convey.Convey("TestNewDialector", t, func() {
		cfg := &instanceConfig{MaxOpen: 10, MaxIdle: 2}

		convey.Convey("default is mysql", func() {
			for _, driver := range []driverType{"", driverMySQL, "unknown"} {
				d, pool, err := newDialector(driver, cfg)
				assert.Nil(t, err)
				assert.Equal(t, "mysql", d.Name())
				// 连接池参数按实例设置
				assert.Equal(t, 10, pool.Stats().MaxOpenConnections)
				assert.Nil(t, pool.Close())
			}
		})

		convey.Convey("postgres", func() {
			d, pool, err := newDialector(driverPostgres, cfg)
			assert.Nil(t, err)
			assert.Equal(t, "postgres", d.Name())
			assert.Equal(t, 10, pool.Stats().MaxOpenConnections)
			assert.Nil(t, pool.Close())
		})
	})
}

func TestNewDialectors(t *testing.T) {
	convey.Convey("TestNewDialectors", t, func() {
		convey.Convey("each instance has its own pool config", func() {
			dialectors, pools, err := newDialectors(driverMySQL, []*instanceConfig{
				{MaxOpen: 20, MaxIdle: 5},
				{MaxOpen: 10, MaxIdle: 1},
			})
			assert.Nil(t, err)
			assert.Len(t, dialectors, 2)
			assert.Len(t, pools, 2)
			assert.Equal(t, 20, pools[0].Stats().MaxOpenConnections)
			assert.Equal(t, 10, pools[1].Stats().MaxOpenConnections)

			for _, pool := range pools {
				assert.Nil(t, pool.Close())
			}
		})
	})
}

var _ promGorm.Metrics = (*fakeMetrics)(nil)

type fakeMetrics struct {
	pools []string
}

func (m *fakeMetrics) Observe(context.Context, *dbstage.Stats) {}

func (m *fakeMetrics) ObservePool(dbName string, _ *sql.DB) {
	m.pools = append(m.pools, dbName)
}

func TestWithMetrics(t *testing.T) {
	convey.Convey("TestWithMetrics", t, func() {
		convey.Convey("metrics disabled by default", func() {
			assert.Nil(t, defaultOptions().metrics)
		})

		convey.Convey("enabled", func() {
			o := defaultOptions()
			WithMetrics(&fakeMetrics{})(o)
			assert.NotNil(t, o.metrics)
		})
	})
}

func TestRegisterPools(t *testing.T) {
	convey.Convey("TestRegisterPools", t, func() {
		cfgs := []*instanceConfig{{Host: "127.0.0.1", Port: "3306", DB: "db"}}
		newPool := func() *sql.DB {
			pool, err := sql.Open("mysql", "user:pass@tcp(127.0.0.1:3306)/db")
			assert.Nil(t, err)
			return pool
		}

		convey.Convey("plugin is nil", func() {
			pool := newPool()
			defer func() { assert.Nil(t, pool.Close()) }()

			registerPools(&Orm{opts: defaultOptions()}, cfgs, []*sql.DB{pool})
		})

		convey.Convey("metrics is nil", func() {
			pool := newPool()
			defer func() { assert.Nil(t, pool.Close()) }()

			registerPools(&Orm{opts: &options{plugin: dbstage.New()}}, cfgs, []*sql.DB{pool})
		})

		convey.Convey("pool stats reported by instance", func() {
			pool := newPool()
			defer func() { assert.Nil(t, pool.Close()) }()

			m := &fakeMetrics{}
			registerPools(&Orm{opts: &options{metrics: m, plugin: dbstage.New()}}, cfgs, []*sql.DB{pool})
			assert.Equal(t, []string{"127.0.0.1:3306/db"}, m.pools)
		})
	})
}

func TestWithGormConfig(t *testing.T) {
	convey.Convey("TestWithGormConfig", t, func() {
		convey.Convey("default config", func() {
			orm := newOrm()
			assert.True(t, orm.opts.config.SkipDefaultTransaction)
		})

		convey.Convey("nil config keeps default", func() {
			orm := newOrm(WithGormConfig(nil))
			assert.True(t, orm.opts.config.SkipDefaultTransaction)
		})

		convey.Convey("config replaces default as is", func() {
			cfg := &gormio.Config{PrepareStmt: true}
			orm := newOrm(WithGormConfig(cfg))
			assert.False(t, orm.opts.config.SkipDefaultTransaction)
			assert.True(t, orm.opts.config.PrepareStmt)
			assert.NotSame(t, cfg, orm.opts.config)
		})

		convey.Convey("WithLogger overrides config logger regardless of order", func() {
			l, _ := logger.NewGorm(&logger.GormConfig{})
			for _, opts := range [][]Option{
				{WithLogger(l), WithGormConfig(&gormio.Config{Logger: gormLogger.Discard})},
				{WithGormConfig(&gormio.Config{Logger: gormLogger.Discard}), WithLogger(l)},
			} {
				assert.Same(t, l, newOrm(opts...).opts.config.Logger)
			}
		})

		convey.Convey("caller config not modified", func() {
			l, _ := logger.NewGorm(&logger.GormConfig{})
			cfg := &gormio.Config{Logger: gormLogger.Discard}
			newOrm(WithGormConfig(cfg), WithLogger(l))
			assert.Equal(t, gormLogger.Discard, cfg.Logger)
		})
	})
}

func TestWithPlugin(t *testing.T) {
	convey.Convey("TestWithPlugin", t, func() {
		convey.Convey("nil by default", func() {
			assert.Nil(t, newOrm().opts.plugin)
		})

		convey.Convey("injected", func() {
			p := dbstage.New(&fakeMetrics{})
			assert.Same(t, p, newOrm(WithPlugin(p)).opts.plugin)
		})

		convey.Convey("metrics does not create plugin", func() {
			assert.Nil(t, newOrm(WithMetrics(&fakeMetrics{})).opts.plugin)
		})
	})
}
