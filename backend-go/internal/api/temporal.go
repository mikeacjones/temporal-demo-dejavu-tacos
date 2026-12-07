package api

import (
	"context"
	"crypto/tls"
	"sync"

	"go.temporal.io/sdk/client"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/config"
)

// TemporalStarter abstracts Temporal workflow operations for testability.
type TemporalStarter interface {
	StartOrderWorkflow(ctx context.Context, workflowID string, input map[string]any) (runID string, err error)
	SignalOrderReady(ctx context.Context, workflowID string) error
	Close()
}

type LazyTemporalClient struct {
	cfg    config.Config
	mu     sync.Mutex
	client client.Client
}

func NewLazyTemporalClient(cfg config.Config) *LazyTemporalClient {
	return &LazyTemporalClient{cfg: cfg}
}

func (l *LazyTemporalClient) getClient() (client.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil {
		return l.client, nil
	}

	opts := client.Options{
		HostPort:  l.cfg.TemporalAddress,
		Namespace: l.cfg.TemporalNamespace,
	}
	if l.cfg.TemporalTLS {
		opts.ConnectionOptions = client.ConnectionOptions{
			TLS: &tls.Config{MinVersion: tls.VersionTLS12},
		}
	}
	if l.cfg.TemporalAPIKey != "" {
		opts.Credentials = client.NewAPIKeyStaticCredentials(l.cfg.TemporalAPIKey)
	}

	c, err := client.Dial(opts)
	if err != nil {
		return nil, err
	}
	l.client = c
	return c, nil
}

func (l *LazyTemporalClient) StartOrderWorkflow(ctx context.Context, workflowID string, input map[string]any) (string, error) {
	c, err := l.getClient()
	if err != nil {
		return "", err
	}
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: l.cfg.TemporalTaskQueue,
	}, "OrderWorkflow", input)
	if err != nil {
		return "", err
	}
	return run.GetRunID(), nil
}

func (l *LazyTemporalClient) SignalOrderReady(ctx context.Context, workflowID string) error {
	c, err := l.getClient()
	if err != nil {
		return err
	}
	return c.SignalWorkflow(ctx, workflowID, "", "order_ready", nil)
}

func (l *LazyTemporalClient) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil {
		l.client.Close()
		l.client = nil
	}
}
