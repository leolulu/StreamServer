package server

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"streamserver/internal/share"
	"streamserver/internal/transcode"
)

type probeCall struct {
	done chan struct{}
	info transcode.Info
	err  error
}

type probeCache struct {
	ctx     context.Context
	mu      sync.Mutex
	entries map[share.File]*probeCall
	binary  string
}

func newProbeCache(ctx context.Context, binary string) *probeCache {
	return &probeCache{ctx: ctx, binary: binary, entries: make(map[share.File]*probeCall)}
}

func (pc *probeCache) get(ctx context.Context, src share.File, slots chan struct{}) (transcode.Info, error) {
	pc.mu.Lock()
	call := pc.entries[src]
	if call == nil {
		call = pc.start(src, slots)
	}
	pc.mu.Unlock()
	select {
	case <-call.done:
		return call.info, call.err
	case <-ctx.Done():
		return transcode.Info{}, ctx.Err()
	}
}

// Called under pc.mu. The probe is shared by every video element that
// opens the URL. Any one of them may close while others still need it.
func (pc *probeCache) start(src share.File, slots chan struct{}) *probeCall {
	if len(pc.entries) >= 512 {
		for k, old := range pc.entries {
			select {
			case <-old.done:
				delete(pc.entries, k)
			default:
				continue
			}
			break
		}
	}
	call := &probeCall{done: make(chan struct{})}
	pc.entries[src] = call
	go pc.run(src, call, slots)
	return call
}

func (pc *probeCache) run(src share.File, call *probeCall, slots chan struct{}) {
	ctx, cancel := context.WithTimeout(pc.ctx, 25*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		call.info, call.err = transcode.ReadProbe(ctx, pc.binary, src.Path)
		<-slots
	case <-ctx.Done():
		call.err = ctx.Err()
	}
	// Log once per probe, including requests made from the management page.
	if call.err != nil && !errors.Is(call.err, context.Canceled) {
		var exit *exec.ExitError
		if errors.As(call.err, &exit) && len(exit.Stderr) > 0 {
			log.Printf("媒体探测失败 %q: %v, FFprobe: %.1024q", src.Path, call.err, strings.TrimSpace(string(exit.Stderr)))
		} else {
			log.Printf("媒体探测失败 %q: %v", src.Path, call.err)
		}
	}
	pc.mu.Lock()
	if call.err != nil {
		delete(pc.entries, src)
	}
	close(call.done)
	pc.mu.Unlock()
}
