package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/checker"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

type Config struct {
	Controller  string `yaml:"controller"`
	StateFile   string `yaml:"state_file"`
	Concurrency int    `yaml:"concurrency"`
	BatchSize   int    `yaml:"batch_size"`
	PollSeconds int    `yaml:"poll_seconds"`
	AllowHTTP   bool   `yaml:"allow_http"`
}

type State struct {
	Agent   model.Agent    `json:"agent"`
	Token   string         `json:"token"`
	Pending []model.Result `json:"pending"`
}

type Client struct {
	Config Config
	HTTP   *http.Client
	Log    *slog.Logger
	State  State
}

type HTTPError struct{ Status int }

func (e HTTPError) Error() string {
	return fmt.Sprintf("controller returned HTTP %d", e.Status)
}

func New(cfg Config, log *slog.Logger) (*Client, error) {
	if err := config.HTTPURL(cfg.Controller); err != nil {
		return nil, err
	}
	u, _ := url.Parse(cfg.Controller)
	if u.Scheme != "https" && !cfg.AllowHTTP {
		return nil, errors.New("agent requires HTTPS; allow_http is only for trusted development networks")
	}
	if cfg.Concurrency < 1 || cfg.Concurrency > 512 || cfg.BatchSize < 1 || cfg.BatchSize > 512 || cfg.PollSeconds < 1 || cfg.PollSeconds > 60 || cfg.StateFile == "" {
		return nil, errors.New("invalid concurrency, batch size, polling interval or state file")
	}
	client := &Client{
		Config: cfg, Log: log,
		HTTP: &http.Client{
			Timeout:       20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	data, err := os.ReadFile(cfg.StateFile)
	if err == nil {
		info, statErr := os.Stat(cfg.StateFile)
		if statErr != nil || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("agent state file must be private (chmod 600)")
		}
		if err = json.Unmarshal(data, &client.State); err != nil {
			return nil, errors.New("agent state file is corrupt; refusing to discard credentials or pending results")
		}
		if len(client.State.Token) != 64 || client.State.Agent.ID == "" || len(client.State.Pending) > 512 {
			return nil, errors.New("invalid persisted agent state")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return client, nil
}

func (c *Client) request(ctx context.Context, path string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Config.Controller, "/")+"/api/v1/agent/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.State.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.State.Token)
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return errors.New("controller connection failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return HTTPError{Status: response.StatusCode}
	}
	if output == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		return err
	}
	return json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(output)
}

func (c *Client) save() error {
	// Persist results before sending. Rename keeps a crash from truncating the
	// only copy of the identity; fsync makes successful writes durable.
	dir := filepath.Dir(c.Config.StateFile)
	f, err := os.CreateTemp(dir, ".agent-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		err = json.NewEncoder(f).Encode(c.State)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), c.Config.StateFile); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (c *Client) Register(ctx context.Context, provisionToken string) error {
	if c.State.Token != "" {
		return nil
	}
	if len(provisionToken) != 64 {
		return errors.New("NRA_PROVISION_TOKEN is required for first registration")
	}
	var response struct {
		Agent model.Agent `json:"agent"`
		Token string      `json:"token"`
	}
	if err := c.request(ctx, "register", map[string]string{"token": provisionToken}, &response); err != nil {
		return err
	}
	c.State = State{Agent: response.Agent, Token: response.Token, Pending: []model.Result{}}
	return c.save()
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Client) flush(ctx context.Context) error {
	size := len(c.State.Pending)
	for len(c.State.Pending) > 0 {
		size = min(size, len(c.State.Pending))
		err := c.request(ctx, "results", map[string]any{"results": c.State.Pending[:size]}, nil)
		var status HTTPError
		if errors.As(err, &status) && status.Status == http.StatusConflict {
			// One expired lease rejects the transaction. Retry individually so
			// valid results for other targets survive an edit or a long outage.
			if size > 1 {
				size = 1
				continue
			}
			c.Log.Warn("discarding result whose lease expired", "task_id", c.State.Pending[0].TaskID)
			err = nil
		}
		if err != nil {
			return err
		}
		c.State.Pending = c.State.Pending[size:]
		if err = c.save(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) Cycle(ctx context.Context) error {
	if err := c.flush(ctx); err != nil {
		return err
	}
	var response struct {
		Tasks []model.Task `json:"tasks"`
	}
	limit := min(c.Config.BatchSize, c.Config.Concurrency, c.State.Agent.Capacity)
	if err := c.request(ctx, "tasks", map[string]int{"limit": limit}, &response); err != nil {
		return err
	}
	if len(response.Tasks) > limit {
		return errors.New("controller exceeded requested task bound")
	}
	for _, task := range response.Tasks {
		if task.TimeoutMS < 1 || task.TimeoutMS > 60000 || task.Port < 1 || task.Port > 65535 || model.ValidateHost(task.Host) != nil || task.AgentID != c.State.Agent.ID {
			return errors.New("controller returned an invalid assignment")
		}
	}
	c.State.Pending = checker.Run(ctx, response.Tasks, c.Config.Concurrency)
	if err := c.save(); err != nil {
		return err
	}
	return c.flush(ctx)
}

func (c *Client) Run(ctx context.Context) error {
	if c.State.Token == "" {
		return errors.New("agent is not registered")
	}
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		for ctx.Err() == nil {
			if err := c.request(ctx, "heartbeat", map[string]string{"last_error": ""}, nil); err != nil {
				c.Log.Warn("heartbeat failed", "error", err)
			}
			if !wait(ctx, 15*time.Second) {
				return
			}
		}
	}()
	defer func() { <-heartbeatDone }()
	backoff := time.Second
	for ctx.Err() == nil {
		err := c.Cycle(ctx)
		if err != nil {
			c.Log.Warn("monitoring cycle failed", "error", err)
			if !wait(ctx, backoff+time.Duration(rand.Int64N(int64(backoff/2)+1))) {
				break
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		if !wait(ctx, time.Duration(c.Config.PollSeconds)*time.Second) {
			break
		}
	}
	return nil
}
