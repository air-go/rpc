package dbstage

import (
	"context"
	"testing"
	"time"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
	gormLogger "gorm.io/gorm/logger"

	lc "github.com/air-go/rpc/library/context"
	mockGorm "github.com/air-go/rpc/mock/tools/gorm"
)

type StageParent struct {
	ID       uint
	Name     string
	Children []StageChild `gorm:"foreignKey:ParentID"`
}

func (StageParent) TableName() string { return "stage_parents" }

type StageChild struct {
	ID       uint
	ParentID uint
}

func (StageChild) TableName() string { return "stage_children" }

type recorder struct {
	stats []*Stats
}

func (r *recorder) Observe(ctx context.Context, stats *Stats) {
	r.stats = append(r.stats, stats)
}

// traceLogger 记录 gorm 调用 Trace 时 ctx 中的 Stats
type traceLogger struct {
	gormLogger.Interface
	stats []*Stats
}

func (l *traceLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	stats, _ := lc.ValueDBStats(ctx).(*Stats)
	l.stats = append(l.stats, stats)
}

func newTestDB(t *testing.T, register bool) (*gorm.DB, *recorder) {
	r := &recorder{}
	p := New(r)

	db := mockGorm.NewMemoryDB()
	assert.Nil(t, db.AutoMigrate(&StageParent{}, &StageChild{}))
	assert.Nil(t, db.Use(p))
	if register {
		sqlDB, err := db.DB()
		assert.Nil(t, err)
		p.RegisterPool("mem", "1", sqlDB)
	}
	return db, r
}

func TestPlugin_observe(t *testing.T) {
	convey.Convey("TestPlugin_observe", t, func() {
		convey.Convey("stats", func() {
			db, r := newTestDB(t, true)

			assert.Nil(t, db.Create(&StageParent{Name: "a"}).Error)

			assert.Len(t, r.stats, 1)
			s := r.stats[0]
			assert.Equal(t, "mem", s.ServerIP)
			assert.Equal(t, "1", s.ServerPort)
			assert.Equal(t, "INSERT", s.Operation)
			assert.Equal(t, "stage_parents", s.Table)
			assert.Nil(t, s.Err)
			assert.True(t, s.Prepare >= 0 && s.Execute > 0 && s.After >= 0)
			assert.Equal(t, s.Prepare+s.Execute+s.After, s.Total())
			// 内存库 MaxOpenConns 为 1
			assert.Equal(t, 1, s.Pool.MaxOpenConnections)
		})

		convey.Convey("error", func() {
			db, r := newTestDB(t, true)

			assert.NotNil(t, db.Table("not_exists").Find(&[]StageParent{}).Error)

			assert.Len(t, r.stats, 1)
			assert.NotNil(t, r.stats[0].Err)
		})

		convey.Convey("unregistered pool", func() {
			db, r := newTestDB(t, false)

			assert.Nil(t, db.Find(&[]StageParent{}).Error)

			assert.Len(t, r.stats, 1)
			assert.Equal(t, "", r.stats[0].ServerIP)
			assert.Equal(t, "", r.stats[0].ServerPort)
			assert.Equal(t, 0, r.stats[0].Pool.MaxOpenConnections)
		})

		convey.Convey("transaction uses primary pool", func() {
			db, r := newTestDB(t, true)

			assert.Nil(t, db.Transaction(func(tx *gorm.DB) error {
				return tx.Create(&StageParent{Name: "tx"}).Error
			}))

			assert.Len(t, r.stats, 1)
			assert.Equal(t, "mem", r.stats[0].ServerIP)
			// 事务持有连接，执行前快照即可看到
			assert.Equal(t, 1, r.stats[0].Pool.InUse)
		})

		convey.Convey("preload sub query has its own stats", func() {
			db, r := newTestDB(t, true)
			assert.Nil(t, db.Create(&StageParent{Name: "a"}).Error)
			r.stats = nil

			assert.Nil(t, db.Preload("Children").Find(&[]StageParent{}).Error)

			assert.Len(t, r.stats, 2)
			assert.NotSame(t, r.stats[0], r.stats[1])
			assert.Equal(t, "stage_children", r.stats[0].Table)
			assert.Equal(t, "stage_parents", r.stats[1].Table)
		})

		convey.Convey("dry run", func() {
			db, r := newTestDB(t, true)

			assert.NotEmpty(t, db.Session(&gorm.Session{DryRun: true}).Find(&[]StageParent{}).Statement.SQL.String())

			assert.Len(t, r.stats, 0)
		})
	})
}

func TestPlugin_logger(t *testing.T) {
	convey.Convey("TestPlugin_logger", t, func() {
		db, r := newTestDB(t, true)
		l := &traceLogger{Interface: db.Logger}
		db = db.Session(&gorm.Session{Logger: l})

		var count int64
		assert.Nil(t, db.Create(&StageParent{Name: "a"}).Error)
		assert.Nil(t, db.Model(&StageParent{}).Count(&count).Error)
		assert.Nil(t, db.Exec("update stage_parents set name = ?", "b").Error)

		// Trace 在全部 callback 之后调用，取到的就是 Observer 收到的同一份 Stats
		assert.Len(t, l.stats, 3)
		assert.Equal(t, r.stats, l.stats)
	})
}

func TestNew_nilObserver(t *testing.T) {
	convey.Convey("TestNew_nilObserver", t, func() {
		var o Observer
		db := mockGorm.NewMemoryDB()
		assert.Nil(t, db.AutoMigrate(&StageParent{}))
		assert.Nil(t, db.Use(New(o, nil)))
		assert.NotPanics(t, func() {
			assert.Nil(t, db.Create(&StageParent{Name: "a"}).Error)
		})
	})
}
