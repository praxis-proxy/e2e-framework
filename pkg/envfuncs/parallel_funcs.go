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

package envfuncs

import (
	"context"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"golang.org/x/sync/errgroup"
)

// Parallel groups independent environment functions into one concurrent stage.
// The first function error cancels the shared child context. Parallel waits for
// every function to finish before returning that error. Functions must observe
// cancellation themselves; Parallel cannot interrupt a function that ignores it.
// If no function fails, the parent's context error is returned, if any.
// Nil functions are skipped. An already canceled context prevents any execution.
//
// Functions share cfg and the child context, so concurrent mutations of cfg or
// other shared state require synchronization. Returned contexts are discarded,
// even for a single function; Parallel always returns the original parent
// context. Use sequential Setup calls for functions that exchange context values.
func Parallel(fns ...env.Func) env.Func {
	return func(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
		if err := ctx.Err(); err != nil {
			return ctx, err
		}
		group, child := errgroup.WithContext(ctx)
		for _, fn := range fns {
			if fn == nil {
				continue
			}
			group.Go(func() error {
				_, err := fn(child, cfg)
				return err
			})
		}
		if err := group.Wait(); err != nil {
			return ctx, err
		}
		return ctx, ctx.Err()
	}
}
