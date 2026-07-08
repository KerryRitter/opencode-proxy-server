package metrics

import (
	"encoding/json"
	"sync/atomic"
	"time"
)

type Snapshot struct {
	StartedAt          time.Time `json:"started_at"`
	UptimeSecs         float64   `json:"uptime_secs"`
	RequestsTotal      int64     `json:"requests_total"`
	RequestsOK         int64     `json:"requests_ok"`
	RequestsError      int64     `json:"requests_error"`
	ChatCompletions    int64     `json:"chat_completions"`
	InFlight           int64     `json:"in_flight"`
	QueueWaitTotalMs   int64     `json:"queue_wait_total_ms"`
	LatencyTotalMs     int64     `json:"latency_total_ms"`
	TokensInput        int64     `json:"tokens_input"`
	TokensOutput       int64     `json:"tokens_output"`
	BackendErrors      int64     `json:"backend_errors"`
}

type Collector struct {
	startedAt        time.Time
	requestsTotal    atomic.Int64
	requestsOK       atomic.Int64
	requestsError    atomic.Int64
	chatCompletions  atomic.Int64
	inFlight         atomic.Int64
	queueWaitTotalMs atomic.Int64
	latencyTotalMs   atomic.Int64
	tokensInput      atomic.Int64
	tokensOutput     atomic.Int64
	backendErrors    atomic.Int64
}

func New() *Collector {
	return &Collector{startedAt: time.Now()}
}

func (c *Collector) IncInFlight()  { c.inFlight.Add(1) }
func (c *Collector) DecInFlight()  { c.inFlight.Add(-1) }
func (c *Collector) IncRequests()  { c.requestsTotal.Add(1) }
func (c *Collector) IncOK()        { c.requestsOK.Add(1) }
func (c *Collector) IncError()     { c.requestsError.Add(1) }
func (c *Collector) IncChat()      { c.chatCompletions.Add(1) }
func (c *Collector) IncBackend()   { c.backendErrors.Add(1) }

func (c *Collector) AddQueueWait(d time.Duration) {
	c.queueWaitTotalMs.Add(d.Milliseconds())
}

func (c *Collector) AddLatency(d time.Duration) {
	c.latencyTotalMs.Add(d.Milliseconds())
}

func (c *Collector) AddTokens(input, output int) {
	if input > 0 {
		c.tokensInput.Add(int64(input))
	}
	if output > 0 {
		c.tokensOutput.Add(int64(output))
	}
}

func (c *Collector) Snapshot() Snapshot {
	return Snapshot{
		StartedAt:        c.startedAt,
		UptimeSecs:       time.Since(c.startedAt).Seconds(),
		RequestsTotal:    c.requestsTotal.Load(),
		RequestsOK:       c.requestsOK.Load(),
		RequestsError:    c.requestsError.Load(),
		ChatCompletions:  c.chatCompletions.Load(),
		InFlight:         c.inFlight.Load(),
		QueueWaitTotalMs: c.queueWaitTotalMs.Load(),
		LatencyTotalMs:   c.latencyTotalMs.Load(),
		TokensInput:      c.tokensInput.Load(),
		TokensOutput:     c.tokensOutput.Load(),
		BackendErrors:    c.backendErrors.Load(),
	}
}

func (c *Collector) JSON() ([]byte, error) {
	return json.Marshal(c.Snapshot())
}
