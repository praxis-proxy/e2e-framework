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

package decoder

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/praxis-proxy/e2e-framework/klient/k8s"
	"github.com/praxis-proxy/e2e-framework/klient/k8s/resources"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// ApplyHandler returns a HandlerFunc that server-side-applies decoded objects.
// Kubernetes requires a FieldManager, supplied through a resources.PatchOption.
// Field ownership is not forced unless the caller explicitly sets Force.
//
// Object namespaces are preserved; callers supply any namespace defaults before
// applying. A private copy is patched so inferred type metadata and API responses
// do not modify the decoded input or introduce server-owned fields on reuse.
func ApplyHandler(r *resources.Resources, opts ...resources.PatchOption) HandlerFunc {
	return func(ctx context.Context, obj k8s.Object) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		gvk, err := apiutil.GVKForObject(obj, r.GetScheme())
		if err != nil {
			return fmt.Errorf("resolve apply kind for %T: %w", obj, err)
		}
		candidate := obj.DeepCopyObject().(k8s.Object)
		candidate.GetObjectKind().SetGroupVersionKind(gvk)
		data, err := json.Marshal(candidate)
		if err != nil {
			return fmt.Errorf("marshal apply %s: %w", gvk, err)
		}
		if err := r.Patch(ctx, candidate, k8s.Patch{PatchType: types.ApplyPatchType, Data: data}, opts...); err != nil {
			return fmt.Errorf("apply %s %s/%s: %w", gvk.Kind, candidate.GetNamespace(), candidate.GetName(), err)
		}
		return nil
	}
}
