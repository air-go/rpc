package logger

import (
	"fmt"
	"net/http"
)

const (
	LogHeader = "Log-Id"
)

const (
	ModuleHTTP       = "HTTP"
	ModuleRPC        = "RPC"
	ModuleMySQL      = "MySQL"
	ModuleRedis      = "Redis"
	ModuleKafka      = "kafka"
	ModuleCron       = "Cron"
	ModuleDiscoverer = "Discoverer"
)

const (
	AppName        = "app_name"
	LogID          = "log_id"
	TraceID        = "trace_id"
	UUID           = "uuid"
	Module         = "module"
	ServiceName    = "service_name"
	RequestHeader  = "request_header"
	ResponseHeader = "response_header"
	Method         = "method"
	API            = "api"
	URI            = "uri"
	Request        = "request"
	Response       = "response"
	Status         = "status"
	ClientIP       = "client_ip"
	ClientPort     = "client_port"
	ServerIP       = "server_ip"
	ServerPort     = "server_port"
	Cost           = "cost"
	Errno          = "errno"
	Slow           = "slow"
	SlowThreshold  = "slow_threshold"

	// 各阶段耗时与连接池字段，由 dbstage 产出，非 db 模块也可复用
	PrepareCost = "prepare_cost"
	ExecCost    = "exec_cost"
	AfterCost   = "after_cost"
	PoolMaxOpen = "pool_max_open"
	PoolOpen    = "pool_open"
	PoolInUse   = "pool_in_use"
	PoolIdle    = "pool_idle"
)

type Fields struct {
	AppName        string      `json:"app_name"`
	LogID          string      `json:"log_id"`
	TraceID        string      `json:"trace_id"`
	Module         string      `json:"module"`
	ServiceName    string      `json:"service_name"`
	RequestHeader  http.Header `json:"request_header"`
	ResponseHeader http.Header `json:"response_header"`
	Method         string      `json:"method"`
	API            string      `json:"api"`
	URI            string      `json:"uri"`
	Request        interface{} `json:"request"`
	Response       interface{} `json:"response"`
	Code           int         `json:"code"`
	ClientIP       string      `json:"client_ip"`
	ClientPort     int         `json:"client_port"`
	ServerIP       string      `json:"server_ip"`
	ServerPort     int         `json:"server_port"`
	Cost           int64       `json:"cost"`
	Error          string      `json:"error"`
	Stack          string      `json:"stack"`
}

var metaFields = map[string]struct{}{
	"app_name": {},
	"log_id":   {},
	"trace_id": {},
}

type Field interface {
	Key() string
	Value() any
}

type field struct {
	key   string
	value any
}

func (f *field) Key() string {
	return f.key
}

func (f *field) Value() any {
	return f.value
}

func Reflect(key string, value any) Field {
	return &field{key: key, value: value}
}

func Error(err any) Field {
	switch e := err.(type) {
	case error:
		return &field{key: "error", value: e.Error()}
	case string:
		return &field{key: "error", value: e}
	default:
		return &field{key: "error", value: fmt.Sprintf("%v", e)}
	}
}

func Stack(s string) Field {
	return &field{key: "stack", value: s}
}
