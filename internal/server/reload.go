package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"streamserver/internal/config"
)

// Only the local file can change settings. A request holds one immutable
// snapshot; waiting for a slow share never blocks publication of a new one.
type localConfig struct {
	path, listen, encoder string
	applied, pending      []byte
	retry                 time.Time
	failed                bool
}

func (f *localConfig) decode(raw []byte) (config.Config, error) {
	c, err := config.Parse(f.path, raw)
	if err != nil {
		return c, err
	}
	if f.listen != "" {
		c.Listen = f.listen
	}
	if f.encoder != "" {
		c.Encoder = f.encoder
	}
	return c, nil
}

func listenHTTP(addr string) (net.Listener, error) {
	network := "tcp"
	if host, _, _ := net.SplitHostPort(addr); host == "0.0.0.0" {
		network = "tcp4"
	}
	return net.Listen(network, addr)
}

type liveServer struct{ current atomic.Pointer[server] }

func (l *liveServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.current.Load().ServeHTTP(w, r)
}

// Keep playlists with their original parameters and encoder. Each segment
// still resolves its path through the *current* set of allowed roots.
func (l *liveServer) publish(c config.Config, selected string) {
	old := l.current.Load()
	old.jobs.Configure(c, selected)
	next := newServer(c, old.jobs, old.probes)
	next.playlistIndex = old.playlistIndex
	for alias, access := range old.access {
		if next.cfg.Shares[alias] == access.root && c.Workers == old.cfg.Workers {
			next.access[alias] = access
		}
	}
	l.current.Store(next)
}

// Wait for two matching reads to avoid applying an editor's partial write.
// Prepare the encoder and socket before changing any state or evicting cache.
func (f *localConfig) poll(ctx context.Context, l *liveServer) (net.Listener, error) {
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(raw, f.applied) {
		f.pending = nil
		f.retry = time.Time{}
		return nil, nil
	}
	if f.pending == nil || !bytes.Equal(raw, f.pending) {
		f.pending, f.retry = raw, time.Time{}
		return nil, nil
	}
	if time.Now().Before(f.retry) {
		return nil, nil
	}
	f.retry = time.Now().Add(20 * time.Second)
	c, err := f.decode(raw)
	if err != nil {
		return nil, err
	}
	old := l.current.Load()
	selected := old.plan.Encoder
	if c.Encoder != old.cfg.Encoder {
		selected, err = old.jobs.DetectEncoder(ctx, c.Encoder)
		if err != nil {
			return nil, err
		}
	}
	var ln net.Listener
	if old.cfg.Listen != c.Listen {
		ln, err = listenHTTP(c.Listen)
		if err != nil {
			return nil, err
		}
	}
	latest, err := os.ReadFile(f.path)
	if err != nil || ctx.Err() != nil || !bytes.Equal(latest, raw) {
		if ln != nil {
			ln.Close()
		}
		f.pending = nil
		return nil, err
	}
	l.publish(c, selected)
	f.applied, f.pending = raw, nil
	log.Printf("本地配置已更新，%d 个共享目录，%d 个转码名额，编码器 %s", len(c.Shares), c.Workers, selected)
	return ln, nil
}

func runHTTP(ctx context.Context, ln net.Listener, app *server, file *localConfig, ready func() error) error {
	var live liveServer
	live.current.Store(app)
	failed := make(chan error, 1)
	start := func(listener net.Listener) *http.Server {
		srv := &http.Server{Handler: &live, ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10,
			BaseContext: func(net.Listener) context.Context { return ctx }}
		go func() {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case failed <- err:
				case <-ctx.Done():
				}
			}
		}()
		return srv
	}
	active := start(ln)
	defer func() { active.Close() }()
	if ready != nil {
		if err := ready(); err != nil {
			return err
		}
	}
	tick := time.NewTicker(600 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case <-tick.C:
			next, err := file.poll(ctx, &live)
			if err != nil {
				if !file.failed {
					log.Printf("配置未生效，保留上次有效配置：%v", err)
				}
				file.failed = true
			} else if file.pending == nil {
				file.failed = false
			}
			app.jobs.SetConfigError(file.failed)
			if next == nil {
				continue
			}
			old := active
			active = start(next)
			fmt.Printf("监听已更改为 %s\n", next.Addr())
			go func() {
				drain, cancel := context.WithTimeout(ctx, 70*time.Second)
				defer cancel()
				if old.Shutdown(drain) != nil {
					old.Close()
				}
			}()
		}
	}
}
