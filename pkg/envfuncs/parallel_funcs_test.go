/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package envfuncs_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/envfuncs"
)

func TestParallelRunsConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	done := make(chan error, 1)
	fn := func(ctx context.Context, _ *envconf.Config) (context.Context, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx, ctx.Err()
		}
		return ctx, nil
	}
	go func() { _, err := envfuncs.Parallel(fn, fn)(ctx, nil); done <- err }()
	// Both functions must start while the other is still blocked.
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("functions did not run concurrently")
		}
	}
	// The stage must remain blocked until both workers are released.
	select {
	case err := <-done:
		t.Fatalf("returned before workers finished: %v", err)
	default:
	}
	finish()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("stage did not finish")
	}
}

func TestParallelCancelsSiblingsAndWaits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	boom := errors.New("setup failed")
	bad := func(ctx context.Context, _ *envconf.Config) (context.Context, error) {
		select {
		case <-started:
			return ctx, boom
		case <-ctx.Done():
			return ctx, ctx.Err()
		}
	}
	sibling := func(child context.Context, _ *envconf.Config) (context.Context, error) {
		close(started)
		<-child.Done()
		close(canceled)
		// Hold cleanup open after cancellation to verify the group joins its workers.
		select {
		case <-release:
		case <-ctx.Done():
		}
		return child, child.Err()
	}
	done := make(chan error, 1)
	go func() { _, err := envfuncs.Parallel(bad, sibling)(ctx, nil); done <- err }()
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("sibling was not canceled")
	}
	select {
	case err := <-done:
		t.Fatalf("returned before sibling cleanup: %v", err)
	default:
	}
	finish()
	select {
	case err := <-done:
		if !errors.Is(err, boom) {
			t.Fatalf("got %v, want setup failure", err)
		}
	case <-ctx.Done():
		t.Fatal("did not finish after cleanup")
	}
	if ctx.Err() != nil {
		t.Fatalf("parent context canceled: %v", ctx.Err())
	}
}

func TestParallelPreservesParentContext(t *testing.T) {
	type key struct{}
	for _, count := range []int{0, 1, 2} {
		ctx := context.WithValue(context.Background(), key{}, "parent")
		cfg := envconf.New()
		children := make(chan context.Context, count)
		fn := func(child context.Context, got *envconf.Config) (context.Context, error) {
			if child.Value(key{}) != "parent" || got != cfg {
				return child, errors.New("parent values or config not passed through")
			}
			children <- child
			return context.WithValue(child, key{}, "discarded"), nil
		}
		var fns []env.Func
		for range count {
			fns = append(fns, fn)
		}
		out, err := envfuncs.Parallel(fns...)(ctx, cfg)
		if err != nil || out != ctx || out.Err() != nil {
			t.Fatalf("count %d: unexpected result: %v, %v", count, out, err)
		}
		for range count {
			if child := <-children; child.Err() == nil {
				t.Fatal("child context was not released")
			}
		}
	}
}

func TestParallelCancellation(t *testing.T) {
	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		called := false
		fn := func(ctx context.Context, _ *envconf.Config) (context.Context, error) { called = true; return ctx, nil }
		out, err := envfuncs.Parallel(fn)(ctx, nil)
		if out != ctx || !errors.Is(err, context.Canceled) || called {
			t.Fatalf("got %v, called=%v", err, called)
		}
	})
	t.Run("callback ignores cancellation error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fn := func(ctx context.Context, _ *envconf.Config) (context.Context, error) { cancel(); return ctx, nil }
		if _, err := envfuncs.Parallel(fn)(ctx, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("nil callbacks", func(t *testing.T) {
		if _, err := envfuncs.Parallel(nil, nil)(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	})
}
