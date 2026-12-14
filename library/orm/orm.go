package orm

import (
	"database/sql"
	"fmt"
	"net/url"
	"time"

	"github.com/pkg/errors"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/plugin/dbresolver"

	"github.com/air-go/rpc/library/dbstage"
	promGorm "github.com/air-go/rpc/library/prometheus/gorm"
)

type driverType string

const (
	driverMySQL    driverType = "mysql"
	driverPostgres driverType = "postgres"
)

const (
	defaultSSLMode  = "disable"
	defaultTimeZone = "Asia/Shanghai"
)

type Config struct {
	ServiceName string
	// Driver 为空时默认使用 mysql
	Driver driverType
	Master *instanceConfig
	Slave  *instanceConfig
}

type instanceConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	DB       string
	Charset  string
	MaxOpen  int
	MaxIdle  int
	// SSLMode 仅 postgres 使用
	SSLMode string
	// TimeZone 对应 postgres 的 TimeZone、mysql 的 loc，为空时 mysql 不传 loc
	TimeZone string
	// ConnMaxLifetime 连接最长复用时间，为 0 时连接不过期
	ConnMaxLifetime time.Duration
	// ConnMaxIdleTime 空闲连接最长存活时间，为 0 时空闲连接不过期
	ConnMaxIdleTime time.Duration
}

type Orm struct {
	*gorm.DB
	opts *options
}

type options struct {
	config  *gorm.Config
	logger  logger.Interface
	tracer  gorm.Plugin
	metrics promGorm.Metrics
	plugin  *dbstage.Plugin
	proxies []*instanceConfig
}

func defaultOptions() *options {
	return &options{
		config: &gorm.Config{
			SkipDefaultTransaction: true,
		},
	}
}

type Option func(o *options)

func WithTrace(tracer gorm.Plugin) Option {
	return func(o *options) {
		o.tracer = tracer
	}
}

// WithLogger 设置后覆盖 WithGormConfig 中的 Logger，与选项顺序无关
func WithLogger(logger logger.Interface) Option {
	return func(o *options) {
		o.logger = logger
	}
}

// WithGormConfig 原样使用传入的 gorm 配置，替换默认配置（含 SkipDefaultTransaction: true）；
// 传入的 config 不会被修改
func WithGormConfig(config *gorm.Config) Option {
	return func(o *options) {
		if config == nil {
			return
		}
		c := *config
		o.config = &c
	}
}

// WithProxy 设置后进入 proxy 模式：读写分离由 proxy 完成，多个 proxy 地址仅做负载均衡，Master/Slave 被忽略
func WithProxy(proxies ...*instanceConfig) Option {
	return func(o *options) {
		o.proxies = proxies
	}
}

// WithPlugin 注入 dbstage 插件，统计每条 SQL 的各阶段耗时与连接池状态，SQL 日志据此输出对应字段；
// 插件会登记当前 Orm 的连接池，不可在多个 Orm 间共用
func WithPlugin(plugin *dbstage.Plugin) Option {
	return func(o *options) {
		o.plugin = plugin
	}
}

// WithMetrics 上报各实例连接池指标；请求与阶段指标需将 metrics 作为 Observer 传给 dbstage.New，并通过 WithPlugin 注入
func WithMetrics(metrics promGorm.Metrics) Option {
	return func(o *options) {
		o.metrics = metrics
	}
}

func NewOrm(cfg *Config, opts ...Option) (*Orm, error) {
	orm := newOrm(opts...)

	// 设置了 proxy 即走 proxy 模式
	if len(orm.opts.proxies) > 0 {
		return newProxyOrm(cfg, orm)
	}
	return newMasterSlaveOrm(cfg, orm)
}

// newOrm 应用默认配置与选项，不建立连接
func newOrm(opts ...Option) *Orm {
	o := defaultOptions()
	for _, opt := range opts {
		opt(o)
	}
	if o.logger != nil {
		o.config.Logger = o.logger
	}

	return &Orm{opts: o}
}

// newProxyOrm proxy 模式：只连接 proxy，读写分离由 proxy 完成，多个 proxy 地址随机负载均衡
func newProxyOrm(cfg *Config, orm *Orm) (*Orm, error) {
	dialectors, pools, err := newDialectors(cfg.Driver, orm.opts.proxies)
	if err != nil {
		return nil, err
	}

	_orm, err := openDB(orm, dialectors, nil)
	if err != nil {
		closePools(pools...)
		return nil, err
	}
	registerPools(orm, orm.opts.proxies, pools)
	return _orm, nil
}

// newMasterSlaveOrm 主从模式：主库写、从库读
func newMasterSlaveOrm(cfg *Config, orm *Orm) (*Orm, error) {
	master, masterPool, err := newDialector(cfg.Driver, cfg.Master)
	if err != nil {
		return nil, err
	}
	slave, slavePool, err := newDialector(cfg.Driver, cfg.Slave)
	if err != nil {
		closePools(masterPool)
		return nil, err
	}

	_orm, err := openDB(orm, []gorm.Dialector{master}, []gorm.Dialector{slave})
	if err != nil {
		closePools(masterPool, slavePool)
		return nil, err
	}
	registerPools(orm, []*instanceConfig{cfg.Master, cfg.Slave}, []*sql.DB{masterPool, slavePool})
	return _orm, nil
}

// registerPools 按实例登记连接池，source 需排在 replica 之前
func registerPools(orm *Orm, cfgs []*instanceConfig, pools []*sql.DB) {
	for i, pool := range pools {
		if orm.opts.plugin != nil {
			orm.opts.plugin.RegisterPool(cfgs[i].Host, cfgs[i].Port, pool)
		}
		if orm.opts.metrics != nil {
			orm.opts.metrics.ObservePool(fmt.Sprintf("%s:%s/%s", cfgs[i].Host, cfgs[i].Port, cfgs[i].DB), pool)
		}
	}
}

// openDB 使用第一个 source 建立连接并注册 dbresolver：sources 间随机负载均衡，replicas 仅读
// 连接池参数已在创建各实例连接池时单独设置，这里不再通过 dbresolver 统一设置
func openDB(orm *Orm, sources, replicas []gorm.Dialector) (*Orm, error) {
	_orm, err := gorm.Open(sources[0], orm.opts.config)
	if err != nil {
		return nil, errors.Wrap(err, "open db conn error")
	}

	if orm.opts.tracer != nil {
		err = _orm.Use(orm.opts.tracer)
		if err != nil {
			return nil, err
		}
	}

	err = _orm.Use(dbresolver.Register(dbresolver.Config{
		Sources:  sources,
		Replicas: replicas,
		Policy:   dbresolver.RandomPolicy{},
	}))
	if err != nil {
		return nil, err
	}

	// 在 dbresolver 之后注册，各阶段计时才能拿到路由后的连接池
	if orm.opts.plugin != nil {
		err = _orm.Use(orm.opts.plugin)
		if err != nil {
			return nil, err
		}
	}

	orm.DB = _orm
	return orm, nil
}

func (orm *Orm) UseWrite() *gorm.DB {
	return orm.Clauses(dbresolver.Write)
}

func (orm *Orm) UseRead() *gorm.DB {
	return orm.Clauses(dbresolver.Read)
}

// newDialectors 为每个实例创建独立连接池，返回 dialector 及对应连接池（供出错时释放）
func newDialectors(driver driverType, cfgs []*instanceConfig) ([]gorm.Dialector, []*sql.DB, error) {
	dialectors := make([]gorm.Dialector, 0, len(cfgs))
	pools := make([]*sql.DB, 0, len(cfgs))
	for _, cfg := range cfgs {
		dialector, pool, err := newDialector(driver, cfg)
		if err != nil {
			closePools(pools...)
			return nil, nil, err
		}
		dialectors = append(dialectors, dialector)
		pools = append(pools, pool)
	}
	return dialectors, pools, nil
}

// newDialector 创建实例的连接池并返回复用该连接池的 dialector，连接池参数按实例单独设置
func newDialector(driver driverType, cfg *instanceConfig) (gorm.Dialector, *sql.DB, error) {
	dsn := getDSN(driver, cfg)
	pool, err := sql.Open(sqlDriverName(driver), dsn)
	if err != nil {
		return nil, nil, errors.Wrap(err, "open db conn error")
	}
	pool.SetMaxOpenConns(cfg.MaxOpen)
	pool.SetMaxIdleConns(cfg.MaxIdle)
	// 0 表示不过期，与 database/sql 默认行为一致
	pool.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	pool.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)

	switch driver {
	case driverPostgres:
		return postgres.New(postgres.Config{DSN: dsn, Conn: pool}), pool, nil
	default:
		return mysql.New(mysql.Config{DSN: dsn, Conn: pool}), pool, nil
	}
}

func closePools(pools ...*sql.DB) {
	for _, pool := range pools {
		_ = pool.Close()
	}
}

func sqlDriverName(driver driverType) string {
	switch driver {
	case driverPostgres:
		// postgres dialector 依赖的 jackc/pgx/v4/stdlib 注册的驱动名
		return "pgx"
	default:
		return "mysql"
	}
}

func getDSN(driver driverType, cfg *instanceConfig) string {
	if driver == driverPostgres {
		return getPostgresDSN(cfg)
	}
	return getMySQLDSN(cfg)
}

func getMySQLDSN(cfg *instanceConfig) string {
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=%s&parseTime=true",
		cfg.User,
		cfg.Password,
		cfg.Host,
		cfg.Port,
		cfg.DB,
		cfg.Charset)

	// loc 含 "/" 等字符，必须转义
	if cfg.TimeZone != "" {
		dsn += "&loc=" + url.QueryEscape(cfg.TimeZone)
	}

	return dsn
}

func getPostgresDSN(cfg *instanceConfig) string {
	sslMode := cfg.SSLMode
	if sslMode == "" {
		sslMode = defaultSSLMode
	}

	timeZone := cfg.TimeZone
	if timeZone == "" {
		timeZone = defaultTimeZone
	}

	return fmt.Sprintf("user=%s password=%s host=%s port=%s dbname=%s sslmode=%s TimeZone=%s",
		cfg.User,
		cfg.Password,
		cfg.Host,
		cfg.Port,
		cfg.DB,
		sslMode,
		timeZone)
}
