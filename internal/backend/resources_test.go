package backend

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

// What ADR-0007 said was missing: instance pods came up with no resources at all. They now get defaults and
// the configuration can raise them. These tests cover the three ways that goes wrong -- the default quietly
// becoming "unlimited", an override silently zeroing the side it did not mention, and a typo reaching the API
// server instead of the config file.

func TestDefaultInstanceResourcesFitAnSSHDaemon(t *testing.T) {
	got, err := parseInstanceResources("test", nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Both sides must be present. A missing limit is not "unlimited" in Kubernetes, it is "whatever the node
	// has", and a memory-hungry image then takes the node down instead of being throttled.
	for _, c := range []struct {
		name string
		list corev1.ResourceList
	}{
		{"requests", got.Requests},
		{"limits", got.Limits},
	} {
		if c.list.Cpu().IsZero() || c.list.Memory().IsZero() {
			t.Fatalf("%s missing a resource: %+v", c.name, c.list)
		}
	}
	// The default must stay small enough that a node holds several instances; this is the number that decides
	// how many, so a change here is a capacity change and deserves a reviewer's attention.
	if got.Requests.Memory().String() != "32Mi" {
		t.Fatalf("default request memory = %s, want 32Mi", got.Requests.Memory().String())
	}
}

func TestConfiguredResourcesOverrideOneFieldAtATime(t *testing.T) {
	got, err := parseInstanceResources("test", &InstanceResources{
		// Only memory on the limit side. cpu and the whole requests side must be untouched: `{memory: 1Gi}`
		// reads as "raise memory", never as "lower cpu to zero".
		Limits: &ResourceSpec{Memory: "1Gi"},
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Limits.Memory().String() != "1Gi" {
		t.Fatalf("limit memory = %s, want 1Gi", got.Limits.Memory().String())
	}
	if got.Limits.Cpu().String() != "500m" {
		t.Fatalf("limit cpu = %s, want the default 500m", got.Limits.Cpu().String())
	}
	if got.Requests.Memory().String() != "32Mi" || got.Requests.Cpu().String() != "10m" {
		t.Fatalf("requests changed by a limits-only override: %+v", got.Requests)
	}
}

func TestMalformedResourceQuantityFailsStartup(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *InstanceResources
		want string
	}{
		{"cpu", &InstanceResources{Limits: &ResourceSpec{CPU: "half a core"}}, "limits.cpu"},
		{"memory", &InstanceResources{Requests: &ResourceSpec{Memory: "32 meg"}}, "requests.memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseInstanceResources("prod", tc.r)
			if err == nil {
				t.Fatal("a malformed quantity was accepted; it would surface as a Pending pod at the first connection")
			}
			// The message must name the field: the operator is looking at a config file, not a deployment.
			if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "prod") {
				t.Fatalf("error does not name the backend and field: %v", err)
			}
		})
	}
}

// TestResourcesReachTheCreatedPod is the part the two unit tests above cannot prove: that the parsed values are
// the ones on the pod the driver creates, not a second copy of the defaults.
func TestResourcesReachTheCreatedPod(t *testing.T) {
	withProbe(t, func(context.Context, string) error { return nil })
	cfg := baseKubeCfg()
	cfg.Provider.Resources = &InstanceResources{Limits: &ResourceSpec{Memory: "2Gi", CPU: "2"}}
	cs := fake.NewSimpleClientset()
	readyPodReactor(cs, "192.0.2.9")
	cfg.Client = cs
	cfg.Dynamic = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{claimGVR: "SandboxClaimList"})

	k, err := NewKubernetes(cfg)
	if err != nil {
		t.Fatalf("NewKubernetes: %v", err)
	}
	if _, err := k.Create(context.Background()); err != nil {
		t.Fatalf("create: %v", err)
	}
	pods, err := cs.CoreV1().Pods("instances").List(context.Background(), metav1.ListOptions{})
	if err != nil || len(pods.Items) != 1 {
		t.Fatalf("pods: %v %v", pods, err)
	}
	res := pods.Items[0].Spec.Containers[0].Resources
	if res.Limits.Memory().String() != "2Gi" || res.Limits.Cpu().String() != "2" {
		t.Fatalf("configured limits not applied: %+v", res.Limits)
	}
	if res.Requests.Memory().String() != "32Mi" {
		t.Fatalf("requests should keep the default when only limits are configured: %+v", res.Requests)
	}
}
