package dbstage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	lc "github.com/air-go/rpc/library/context"
)

// Stats 单条 SQL 的各阶段耗时与执行时的连接池状态
type Stats struct {
	// ServerIP、ServerPort SQL 发往的实例，未登记的连接池为空
	ServerIP   string
	ServerPort string
	// Operation SQL 动词，SQL 未构建时为 processor 名
	Operation string
	Table     string
	// Prepare before hooks、关联预处理
	Prepare time.Duration
	// Execute 构建 SQL、等待连接、执行 SQL、扫描结果
	Execute time.Duration
	// After after hooks、关联写入、预加载
	After time.Duration
	// Pool 执行 SQL 前的连接池快照，未登记的连接池为零值
	Pool sql.DBStats
	Err  error
}

func (s *Stats) Total() time.Duration {
	return s.Prepare + s.Execute + s.After
}

// Observer 每条 SQL 执行结束时被同步调用，不应阻塞
type Observer interface {
	Observe(ctx context.Context, stats *Stats)
}

const (
	pluginName   = "air-go:dbstage"
	recordKey    = "air-go:dbstage:record"
	callbackName = "air-go:dbstage:"
)

// Plugin 统计每条 SQL 的各阶段耗时与连接池状态，写入 Statement.Context 并通知 Observer。
// 需在 dbresolver 之后注册，才能拿到路由后的连接池
type Plugin struct {
	observers []Observer
	mtx       sync.RWMutex
	pools     map[*sql.DB]server
	primary   *sql.DB
}

var _ gorm.Plugin = (*Plugin)(nil)

// New 创建插件，nil Observer 会被忽略
func New(observers ...Observer) *Plugin {
	valid := make([]Observer, 0, len(observers))
	for _, o := range observers {
		if o != nil {
			valid = append(valid, o)
		}
	}
	return &Plugin{
		observers: valid,
		pools:     make(map[*sql.DB]server),
	}
}

func (p *Plugin) Name() string {
	return pluginName
}

// RegisterPool 登记实例连接池，需在执行 SQL 前调用；
// gorm 事务总是从第一个 source 开启，事务内的 SQL 归属第一个登记的连接池
func (p *Plugin) RegisterPool(ip, port string, db *sql.DB) {
	p.mtx.Lock()
	defer p.mtx.Unlock()

	if p.primary == nil {
		p.primary = db
	}
	p.pools[db] = server{ip: ip, port: port}
}

func (p *Plugin) Initialize(db *gorm.DB) (err error) {
	cb := db.Callback()
	processors := []struct {
		op        string
		before    func(string) registrar
		after     func(string) registrar
		first     string // processor 默认的第一个 callback，位于 db_resolver 路由之后
		core      string // 执行 SQL 的 callback
		afterCore string // 紧邻 core 之后的 callback；为空则注册为 core 的 after
	}{
		{"create", toRegistrar(cb.Create().Before), toRegistrar(cb.Create().After), "gorm:before_create", "gorm:create", "gorm:save_after_associations"},
		{"query", toRegistrar(cb.Query().Before), toRegistrar(cb.Query().After), "gorm:query", "gorm:query", "gorm:preload"},
		{"update", toRegistrar(cb.Update().Before), toRegistrar(cb.Update().After), "gorm:setup_reflect_value", "gorm:update", "gorm:save_after_associations"},
		{"delete", toRegistrar(cb.Delete().Before), toRegistrar(cb.Delete().After), "gorm:before_delete", "gorm:delete", "gorm:after_delete"},
		{"row", toRegistrar(cb.Row().Before), toRegistrar(cb.Row().After), "gorm:row", "gorm:row", ""},
		{"raw", toRegistrar(cb.Raw().Before), toRegistrar(cb.Raw().After), "gorm:raw", "gorm:raw", ""},
	}

	for _, proc := range processors {
		// core 的结束点只能注册为后续 callback 的 before：after 会被排到整个链路的末尾
		coreEndRegistrar := proc.after(proc.core)
		if proc.afterCore != "" {
			coreEndRegistrar = proc.before(proc.afterCore)
		}

		err = errors.Join(
			proc.before(proc.first).Register(callbackName+"begin", begin),
			proc.before(proc.core).Register(callbackName+"core_begin", p.coreBegin),
			coreEndRegistrar.Register(callbackName+"core_end", coreEnd),
			proc.after("*").Register(callbackName+"end", p.end(proc.op)),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// registrar Before/After 返回的 callback 类型未导出，转成接口便于按 processor 批量注册
type registrar interface {
	Register(name string, fn func(*gorm.DB)) error
}

func toRegistrar[T any](f func(string) T) func(string) registrar {
	return func(name string) registrar {
		return any(f(name)).(registrar)
	}
}

// server 连接池对应的实例地址
type server struct {
	ip   string
	port string
}

// record 各阶段的时间戳，按 statement 存放在 Settings 中
type record struct {
	begin     time.Time
	coreBegin time.Time
	coreEnd   time.Time
	server    server
	pool      sql.DBStats
}

func recordOf(db *gorm.DB) *record {
	r, _ := db.Get(recordKey)
	rec, _ := r.(*record)
	return rec
}

func begin(db *gorm.DB) {
	db.Set(recordKey, &record{begin: time.Now()})
}

// coreBegin 在获取连接前快照连接池，反映这条 SQL 取连接时的池压力
func (p *Plugin) coreBegin(db *gorm.DB) {
	if r := recordOf(db); r != nil {
		r.server, r.pool = p.snapshot(db.Statement.ConnPool)
		r.coreBegin = time.Now()
	}
}

func coreEnd(db *gorm.DB) {
	if r := recordOf(db); r != nil {
		r.coreEnd = time.Now()
	}
}

func (p *Plugin) end(op string) func(*gorm.DB) {
	return func(db *gorm.DB) {
		if db.DryRun {
			return
		}

		r := recordOf(db)
		if r == nil {
			return
		}

		now := time.Now()
		// 未执行到核心 callback，execute 耗时记为 0
		if r.coreBegin.IsZero() {
			r.coreBegin, r.coreEnd = now, now
			r.server, _ = p.snapshot(db.Statement.ConnPool)
		} else if r.coreEnd.IsZero() {
			r.coreEnd = r.coreBegin
		}

		stats := &Stats{
			ServerIP:   r.server.ip,
			ServerPort: r.server.port,
			Operation:  operation(db, op),
			Table:      db.Statement.Table,
			Prepare:    r.coreBegin.Sub(r.begin),
			Execute:    r.coreEnd.Sub(r.coreBegin),
			After:      now.Sub(r.coreEnd),
			Pool:       r.pool,
			Err:        db.Error,
		}

		// gorm 在全部 callback 之后才调用 Logger.Trace，因此 Trace 中可以从 ctx 取到
		db.Statement.Context = lc.WithDBStats(db.Statement.Context, stats)
		for _, o := range p.observers {
			o.Observe(db.Statement.Context, stats)
		}
	}
}

// snapshot 未登记的连接池不归属任何实例
func (p *Plugin) snapshot(connPool gorm.ConnPool) (server, sql.DBStats) {
	p.mtx.RLock()
	defer p.mtx.RUnlock()

	db, ok := connPool.(*sql.DB)
	if !ok {
		if _, isTx := connPool.(gorm.TxCommitter); !isTx || p.primary == nil {
			return server{}, sql.DBStats{}
		}
		db = p.primary
	}

	s, ok := p.pools[db]
	if !ok {
		return server{}, sql.DBStats{}
	}
	return s, db.Stats()
}

// operation 取 SQL 动词，SQL 尚未构建时使用 processor 名
func operation(db *gorm.DB, processor string) string {
	verbs := strings.Fields(db.Statement.SQL.String())
	if len(verbs) == 0 {
		return processor
	}
	return strings.ToUpper(verbs[0])
}
