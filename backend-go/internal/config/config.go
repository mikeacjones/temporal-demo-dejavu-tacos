package config

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                  string
	InternalPort          string
	TemporalAddress       string
	TemporalNamespace     string
	TemporalAPIKey        string
	TemporalTLS           bool
	TemporalTaskQueue     string
	TemporalUIURL         string
	HideTemporalUI        bool
	WorkerLanguage        string
	KitchenWaitTimeout    time.Duration
	SessionTTL            time.Duration
	SweepInterval         time.Duration
	MaxSessions           int
	MaxActiveOrders       int
	MaxOrdersPerSession   int
	OrderRateLimitPerMin  float64
	OrderRateBurst        int
	AllowedOrigins        []string
	StaticDir             string
	ExposeInternalOnMain  bool
}

func Load() Config {
	apiKey := strings.TrimSpace(os.Getenv("TEMPORAL_API_KEY"))
	targetHost := firstNonEmpty(
		os.Getenv("TEMPORAL_ENDPOINT"),
		os.Getenv("TEMPORAL_ADDRESS"),
		"localhost:7233",
	)
	namespace := firstNonEmpty(os.Getenv("TEMPORAL_NAMESPACE"), "default")
	taskQueue := firstNonEmpty(os.Getenv("TEMPORAL_TASK_QUEUE"), "dejavu-tacos")

	var allowedOrigins []string
	if raw := strings.TrimSpace(os.Getenv("DEJAVU_ALLOWED_ORIGINS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if o := strings.TrimSpace(part); o != "" {
				allowedOrigins = append(allowedOrigins, o)
			}
		}
	}

	return Config{
		Port:                 firstNonEmpty(os.Getenv("PORT"), "8000"),
		InternalPort:         firstNonEmpty(os.Getenv("INTERNAL_PORT"), "8001"),
		TemporalAddress:      targetHost,
		TemporalNamespace:    namespace,
		TemporalAPIKey:       apiKey,
		TemporalTLS:          envFlag("TEMPORAL_TLS", apiKey != ""),
		TemporalTaskQueue:    taskQueue,
		TemporalUIURL:        strings.TrimSpace(os.Getenv("TEMPORAL_UI_URL")),
		HideTemporalUI:       envFlag("DEJAVU_HIDE_TEMPORAL_UI", false),
		WorkerLanguage:       firstNonEmpty(os.Getenv("DEJAVU_WORKER_LANGUAGE"), "go"),
		KitchenWaitTimeout:   envDuration("DEJAVU_KITCHEN_WAIT_TIMEOUT", time.Hour),
		SessionTTL:           envDuration("DEJAVU_SESSION_TTL", 20*time.Minute),
		SweepInterval:        envDuration("DEJAVU_SWEEP_INTERVAL", time.Minute),
		MaxSessions:          envInt("DEJAVU_MAX_SESSIONS", 5000),
		MaxActiveOrders:      envInt("DEJAVU_MAX_ACTIVE_ORDERS", 2000),
		MaxOrdersPerSession:  envInt("DEJAVU_MAX_ORDERS_PER_SESSION", 20),
		OrderRateLimitPerMin: envFloat("DEJAVU_ORDER_RATE_LIMIT_PER_MIN", 12),
		OrderRateBurst:       envInt("DEJAVU_ORDER_RATE_BURST", 5),
		AllowedOrigins:       allowedOrigins,
		StaticDir:            strings.TrimSpace(os.Getenv("DEJAVU_STATIC_DIR")),
		ExposeInternalOnMain: envFlag("DEJAVU_EXPOSE_INTERNAL_ON_MAIN", false),
	}
}

func (c Config) TemporalUIBaseURL() string {
	if c.HideTemporalUI {
		return ""
	}
	if c.TemporalUIURL != "" {
		return strings.TrimRight(c.TemporalUIURL, "/")
	}
	if strings.Contains(c.TemporalAddress, "tmprl.cloud") {
		return "https://cloud.temporal.io"
	}
	return "http://localhost:8233"
}

func (c Config) TemporalNamespaceURL() string {
	base := c.TemporalUIBaseURL()
	if base == "" {
		return ""
	}
	return base + "/namespaces/" + url.PathEscape(c.TemporalNamespace) + "/workflows"
}

func (c Config) TemporalWorkflowURL(workflowID, runID string) string {
	base := c.TemporalUIBaseURL()
	if base == "" || workflowID == "" {
		return ""
	}
	ns := url.PathEscape(c.TemporalNamespace)
	wf := url.PathEscape(workflowID)
	if runID != "" {
		return base + "/namespaces/" + ns + "/workflows/" + wf + "/" + url.PathEscape(runID) + "/timeline"
	}
	return base + "/namespaces/" + ns + "/workflows/" + wf
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func envFlag(name string, defaultVal bool) bool {
	val, ok := os.LookupEnv(name)
	if !ok {
		return defaultVal
	}
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return defaultVal
	}
}

func envDuration(name string, defaultVal time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return defaultVal
}

func envInt(name string, defaultVal int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal
	}
	if v, err := strconv.Atoi(raw); err == nil && v > 0 {
		return v
	}
	return defaultVal
}

func envFloat(name string, defaultVal float64) float64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 {
		return v
	}
	return defaultVal
}
