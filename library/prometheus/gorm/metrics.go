package gorm

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/air-go/rpc/library/app"
	"github.com/air-go/rpc/library/dbstage"
)

// stage 标签取值，含义见 dbstage.Stats
const (
	StagePrepare = "prepare"
	StageExecute = "execute"
	StageAfter   = "after"
)

type Options struct {
	// SlowThreshold 慢查询阈值，超过则 db_client_slow_count 自增
	SlowThreshold time.Duration
	Registerer    prometheus.Registerer
}

type OptionFunc func(*Options)

func WithSlowThreshold(threshold time.Duration) OptionFunc {
	return func(o *Options) {
		o.SlowThreshold = threshold
	}
}

func WithRegisterer(registerer prometheus.Registerer) OptionFunc {
	return func(o *Options) {
		o.Registerer = registerer
	}
}

func defaultOptions() *Options {
	return &Options{
		SlowThreshold: 1000 * time.Millisecond,
		Registerer:    prometheus.DefaultRegisterer,
	}
}

var (
	once    sync.Once
	shared  *dbCollectors
	labels  = []string{"service_name", "server_ip", "server_port", "operation", "table"}
	stageLs = []string{"service_name", "server_ip", "server_port", "operation", "stage"}
)

// dbCollectors 请求与阶段指标为进程级单例，多个 Metrics 共用
type dbCollectors struct {
	successCounter *prometheus.CounterVec
	successCost    *prometheus.SummaryVec
	errorCounter   *prometheus.CounterVec
	errorCost      *prometheus.SummaryVec
	slowCounter    *prometheus.CounterVec
	stageCost      *prometheus.SummaryVec
}

func newDBCollectors(registerer prometheus.Registerer) *dbCollectors {
	once.Do(func() {
		quantiles := map[float64]float64{
			0.8:  0.05,
			0.9:  0.02,
			0.95: 0.01,
			0.99: 0.001,
		}
		shared = &dbCollectors{
			successCounter: prometheus.NewCounterVec(prometheus.CounterOpts{
				Namespace: "db_client",
				Name:      "success_count",
				Help:      "db_client success_count",
			}, labels),
			successCost: prometheus.NewSummaryVec(prometheus.SummaryOpts{
				Namespace:  "db_client",
				Name:       "success_cost",
				Objectives: quantiles,
				Help:       "db_client success_cost",
			}, labels),
			errorCounter: prometheus.NewCounterVec(prometheus.CounterOpts{
				Namespace: "db_client",
				Name:      "err_count",
				Help:      "db_client err_count",
			}, labels),
			errorCost: prometheus.NewSummaryVec(prometheus.SummaryOpts{
				Namespace:  "db_client",
				Name:       "err_cost",
				Objectives: quantiles,
				Help:       "db_client err_cost",
			}, labels),
			slowCounter: prometheus.NewCounterVec(prometheus.CounterOpts{
				Namespace: "db_client",
				Name:      "slow_count",
				Help:      "db_client slow_count",
			}, labels),
			stageCost: prometheus.NewSummaryVec(prometheus.SummaryOpts{
				Namespace:  "db_client",
				Name:       "stage_cost",
				Objectives: quantiles,
				Help:       "db_client stage_cost",
			}, stageLs),
		}

		registerer.MustRegister(
			shared.successCounter,
			shared.successCost,
			shared.errorCounter,
			shared.errorCost,
			shared.slowCounter,
			shared.stageCost,
		)
	})

	return shared
}

// Metrics 上报每条 SQL 的请求与各阶段耗时指标，并上报各实例连接池指标
type Metrics interface {
	dbstage.Observer
	// ObservePool 上报实例连接池指标，dbName 作为 db_name 标签；同一 Registerer 内同名只上报首次登记的连接池
	ObservePool(dbName string, db *sql.DB)
}

type metrics struct {
	opts *Options
	cols *dbCollectors
}

var _ Metrics = (*metrics)(nil)

func NewMetrics(opts ...OptionFunc) Metrics {
	return newMetrics(opts...)
}

func newMetrics(opts ...OptionFunc) *metrics {
	option := defaultOptions()
	for _, o := range opts {
		o(option)
	}

	return &metrics{
		opts: option,
		cols: newDBCollectors(option.Registerer),
	}
}

func (m *metrics) ObservePool(dbName string, db *sql.DB) {
	// 主从配置相同或多个 Orm 连同一个库时 dbName 会重复，重复注册不能 panic
	err := m.opts.Registerer.Register(collectors.NewDBStatsCollector(db, dbName))
	if err != nil && !errors.As(err, &prometheus.AlreadyRegisteredError{}) {
		panic(err)
	}
}

func (m *metrics) Observe(_ context.Context, stats *dbstage.Stats) {
	total := stats.Total()
	values := []string{app.Name(), stats.ServerIP, stats.ServerPort, stats.Operation, stats.Table}
	if stats.Err != nil {
		m.cols.errorCounter.WithLabelValues(values...).Inc()
		m.cols.errorCost.WithLabelValues(values...).Observe(total.Seconds())
	} else {
		m.cols.successCounter.WithLabelValues(values...).Inc()
		m.cols.successCost.WithLabelValues(values...).Observe(total.Seconds())
	}

	if m.opts.SlowThreshold != 0 && total > m.opts.SlowThreshold {
		m.cols.slowCounter.WithLabelValues(values...).Inc()
	}

	for stage, cost := range map[string]time.Duration{
		StagePrepare: stats.Prepare,
		StageExecute: stats.Execute,
		StageAfter:   stats.After,
	} {
		m.cols.stageCost.WithLabelValues(app.Name(), stats.ServerIP, stats.ServerPort, stats.Operation, stage).Observe(cost.Seconds())
	}
}
