package main

import (
	"crypto/tls"
	"log"
	"os"
	"strings"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/workflows/go/activities"
	wf "github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/workflows/go/workflows"
)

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

func temporalTargetHost() string {
	if v := strings.TrimSpace(os.Getenv("TEMPORAL_ENDPOINT")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("TEMPORAL_ADDRESS")); v != "" {
		return v
	}
	return "localhost:7233"
}

func main() {
	temporalAddr := temporalTargetHost()
	namespace := strings.TrimSpace(os.Getenv("TEMPORAL_NAMESPACE"))
	if namespace == "" {
		namespace = client.DefaultNamespace
	}
	apiKey := strings.TrimSpace(os.Getenv("TEMPORAL_API_KEY"))
	useTLS := envFlag("TEMPORAL_TLS", apiKey != "")

	backendURL := strings.TrimSpace(os.Getenv("DEJAVU_BACKEND_URL"))
	if backendURL == "" {
		backendURL = "http://localhost:8000"
	}

	taskQueue := strings.TrimSpace(os.Getenv("TEMPORAL_TASK_QUEUE"))
	if taskQueue == "" {
		taskQueue = wf.DefaultTaskQueue
	}

	opts := client.Options{
		HostPort:  temporalAddr,
		Namespace: namespace,
	}
	if useTLS {
		opts.ConnectionOptions = client.ConnectionOptions{
			TLS: &tls.Config{MinVersion: tls.VersionTLS12},
		}
	}
	if apiKey != "" {
		opts.Credentials = client.NewAPIKeyStaticCredentials(apiKey)
	}

	c, err := client.Dial(opts)
	if err != nil {
		log.Fatalln("Unable to create Temporal client:", err)
	}
	defer c.Close()

	w := worker.New(c, taskQueue, worker.Options{})

	// Register workflow — name must match what the backend starts
	w.RegisterWorkflowWithOptions(wf.OrderWorkflow, workflow.RegisterOptions{
		Name: "OrderWorkflow",
	})

	// Register activities with backend client injected
	acts := &activities.Activities{
		Backend: activities.NewBackendClient(backendURL),
	}
	w.RegisterActivity(acts)

	log.Printf("Go worker started, listening on task queue: %s (namespace: %s, tls: %v)", taskQueue, namespace, useTLS)
	log.Printf("Backend URL: %s", backendURL)
	log.Printf("Temporal address: %s", temporalAddr)

	if err := w.Run(worker.InterruptCh()); err != nil {
		log.Fatalln("Unable to start worker:", err)
	}
}
