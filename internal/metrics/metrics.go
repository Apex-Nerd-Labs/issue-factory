package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Registry collects issue-factory Prometheus metrics without external deps.
type Registry struct {
	mu             sync.Mutex
	jobsTotal      map[string]int64
	jobDurationSum map[string]float64
	jobDurationCnt map[string]int64
	tokensTotal    map[string]int64
	costUSDTotal   map[string]float64
	reviewsTotal   map[string]int64
	webhooksTotal  map[string]int64
}

func New() *Registry {
	return &Registry{
		jobsTotal:      map[string]int64{},
		jobDurationSum: map[string]float64{},
		jobDurationCnt: map[string]int64{},
		tokensTotal:    map[string]int64{},
		costUSDTotal:   map[string]float64{},
		reviewsTotal:   map[string]int64{},
		webhooksTotal:  map[string]int64{},
	}
}

func (r *Registry) IncJob(kind, status string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jobsTotal[fmt.Sprintf("kind=%q,status=%q", kind, status)]++
}

func (r *Registry) ObserveJobDuration(kind string, seconds float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := fmt.Sprintf("kind=%q", kind)
	r.jobDurationSum[k] += seconds
	r.jobDurationCnt[k]++
}

func (r *Registry) AddTokens(role, model string, n int) {
	if n <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokensTotal[fmt.Sprintf("role=%q,model=%q", role, model)] += int64(n)
}

func (r *Registry) AddCostUSD(role, model string, usd float64) {
	if usd <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.costUSDTotal[fmt.Sprintf("role=%q,model=%q", role, model)] += usd
}

func (r *Registry) IncReview(outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reviewsTotal[fmt.Sprintf("outcome=%q", outcome)]++
}

func (r *Registry) IncWebhook(event, result string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.webhooksTotal[fmt.Sprintf("event=%q,result=%q", event, result)]++
}

// Handler serves Prometheus text exposition format 0.0.4.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(r.Render()))
	})
}

func (r *Registry) Render() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder

	writeInt := func(name, help string, m map[string]int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s{%s} %d\n", name, k, m[k])
		}
	}
	writeFloat := func(name, help string, m map[string]float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s{%s} %.6f\n", name, k, m[k])
		}
	}

	writeInt("issue_factory_jobs_total", "Total jobs processed by kind and status.", r.jobsTotal)
	writeFloat("issue_factory_job_duration_seconds_sum", "Total job execution duration in seconds.", r.jobDurationSum)
	writeInt("issue_factory_job_duration_seconds_count", "Total job execution count.", r.jobDurationCnt)
	writeInt("issue_factory_tokens_total", "Total LLM tokens consumed.", r.tokensTotal)
	writeFloat("issue_factory_cost_usd_total", "Total LLM cost in USD.", r.costUSDTotal)
	writeInt("issue_factory_reviews_total", "Total PR review outcomes.", r.reviewsTotal)
	writeInt("issue_factory_webhooks_total", "Total GitHub webhook deliveries handled.", r.webhooksTotal)
	return b.String()
}
