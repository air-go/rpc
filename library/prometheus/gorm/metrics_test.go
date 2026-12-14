package gorm

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"

	"github.com/air-go/rpc/library/app"
	"github.com/air-go/rpc/library/dbstage"
	mockGorm "github.com/air-go/rpc/mock/tools/gorm"
)

type MetricParent struct {
	ID   uint
	Name string
}

func (MetricParent) TableName() string { return "metric_parents" }

// 请求与阶段指标为进程级单例，全部测试共用一个 registry
var testRegistry = prometheus.NewRegistry()

func newTestDB(t *testing.T, port string, opts ...OptionFunc) (*gorm.DB, *metrics) {
	m := newMetrics(append(opts, WithRegisterer(testRegistry))...)

	stage := dbstage.New(m)
	db := mockGorm.NewMemoryDB()
	assert.Nil(t, db.Use(stage))
	sqlDB, err := db.DB()
	assert.Nil(t, err)
	stage.RegisterPool("mem", port, sqlDB)
	return db, m
}

func resetShared() {
	shared.successCounter.Reset()
	shared.errorCounter.Reset()
	shared.slowCounter.Reset()
	shared.stageCost.Reset()
}

func requestValues(port, operation, table string) []string {
	return []string{app.Name(), "mem", port, operation, table}
}

func TestMetrics_request(t *testing.T) {
	convey.Convey("TestMetrics_request", t, func() {
		convey.Convey("success", func() {
			db, m := newTestDB(t, "1")
			assert.Nil(t, db.AutoMigrate(&MetricParent{}))
			resetShared()

			assert.Nil(t, db.Create(&MetricParent{Name: "a"}).Error)

			values := requestValues("1", "INSERT", "metric_parents")
			assert.Equal(t, 1.0, testutil.ToFloat64(m.cols.successCounter.WithLabelValues(values...)))
			assert.Equal(t, 0.0, testutil.ToFloat64(m.cols.errorCounter.WithLabelValues(values...)))
			assert.Equal(t, 0.0, testutil.ToFloat64(m.cols.slowCounter.WithLabelValues(values...)))
		})

		convey.Convey("error", func() {
			db, m := newTestDB(t, "2")
			resetShared()

			var parents []MetricParent
			assert.NotNil(t, db.Find(&parents).Error)

			values := requestValues("2", "SELECT", "metric_parents")
			assert.Equal(t, 1.0, testutil.ToFloat64(m.cols.errorCounter.WithLabelValues(values...)))
			assert.Equal(t, 0.0, testutil.ToFloat64(m.cols.successCounter.WithLabelValues(values...)))
		})

		convey.Convey("slow", func() {
			db, m := newTestDB(t, "3", WithSlowThreshold(time.Nanosecond))
			assert.Nil(t, db.AutoMigrate(&MetricParent{}))
			resetShared()

			assert.Nil(t, db.Create(&MetricParent{Name: "a"}).Error)

			assert.Equal(t, 1.0, testutil.ToFloat64(m.cols.slowCounter.WithLabelValues(requestValues("3", "INSERT", "metric_parents")...)))
		})
	})
}

func TestMetrics_stage(t *testing.T) {
	convey.Convey("TestMetrics_stage", t, func() {
		db, m := newTestDB(t, "4")
		assert.Nil(t, db.AutoMigrate(&MetricParent{}))
		resetShared()

		var parents []MetricParent
		assert.Nil(t, db.Find(&parents).Error)

		// 三个阶段各一组样本
		assert.Equal(t, 3, testutil.CollectAndCount(m.cols.stageCost))
	})
}

func TestMetrics_transaction(t *testing.T) {
	convey.Convey("TestMetrics_transaction", t, func() {
		db, m := newTestDB(t, "5")
		assert.Nil(t, db.AutoMigrate(&MetricParent{}))
		resetShared()

		assert.Nil(t, db.Transaction(func(tx *gorm.DB) error {
			return tx.Create(&MetricParent{Name: "tx"}).Error
		}))

		assert.Equal(t, 1.0, testutil.ToFloat64(m.cols.successCounter.WithLabelValues(requestValues("5", "INSERT", "metric_parents")...)))
	})
}

func TestMetrics_pool(t *testing.T) {
	convey.Convey("TestMetrics_pool", t, func() {
		// 连接池指标单独用一个 registry，避免其它用例登记的连接池干扰
		reg := prometheus.NewRegistry()
		db := mockGorm.NewMemoryDB()
		sqlDB, err := db.DB()
		assert.Nil(t, err)
		NewMetrics(WithRegisterer(reg)).ObservePool("mem:6/test", sqlDB)
		// go_sql_* 由 client_golang 的 DBStats collector 输出
		for _, name := range []string{
			"go_sql_max_open_connections",
			"go_sql_open_connections",
			"go_sql_in_use_connections",
			"go_sql_idle_connections",
			"go_sql_wait_count_total",
			"go_sql_wait_duration_seconds_total",
			"go_sql_max_idle_closed_total",
			"go_sql_max_idle_time_closed_total",
			"go_sql_max_lifetime_closed_total",
		} {
			count, err := testutil.GatherAndCount(reg, name)
			assert.Nil(t, err)
			assert.Equal(t, 1, count, name)
		}
	})
}

func TestMetrics_dryRun(t *testing.T) {
	convey.Convey("TestMetrics_dryRun", t, func() {
		db, m := newTestDB(t, "8")
		assert.Nil(t, db.AutoMigrate(&MetricParent{}))
		resetShared()

		assert.NotEmpty(t, db.Session(&gorm.Session{DryRun: true}).Find(&[]MetricParent{}).Statement.SQL.String())
		assert.Equal(t, 0, testutil.CollectAndCount(m.cols.successCounter))
	})
}

func TestMetrics_poolDuplicate(t *testing.T) {
	convey.Convey("TestMetrics_poolDuplicate", t, func() {
		reg := prometheus.NewRegistry()
		m := NewMetrics(WithRegisterer(reg))
		for i := 0; i < 2; i++ {
			sqlDB, err := mockGorm.NewMemoryDB().DB()
			assert.Nil(t, err)
			assert.NotPanics(t, func() { m.ObservePool("mem:7/test", sqlDB) })
		}
		count, err := testutil.GatherAndCount(reg, "go_sql_open_connections")
		assert.Nil(t, err)
		assert.Equal(t, 1, count)
	})
}
