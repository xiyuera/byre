package backend

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The pod belongs to the sandbox controller, so byre can only place the identity on it through the
// claim's additionalPodMetadata. The defect (t_a1c85966) is that the template carried a constant
// `hermes.profile: default`, which reads as an answer while telling every reader the same wrong thing.
// These tests pin the byre half: the operator's own label travels with the claim at creation time.

func claimPodLabels(t *testing.T, obj *unstructured.Unstructured) map[string]interface{} {
	t.Helper()
	labels, found, err := unstructured.NestedMap(obj.Object, "spec", "additionalPodMetadata", "labels")
	if err != nil {
		t.Fatalf("read additionalPodMetadata.labels: %v", err)
	}
	if !found {
		return nil
	}
	return labels
}

func TestClaimCarriesIdentityLabelsInPodMetadata(t *testing.T) {
	cfg := claimConfig()
	cfg.IdentityLabels = func(string) map[string]string {
		return map[string]string{
			"hermes.profile":       "eng",
			"byre.io/identity-ref": "should-not-be-sent", // reserved; not in the controller's allowlist
			"empty":                "",
		}
	}
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-test01", "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE")
	got := claimPodLabels(t, obj)
	if got == nil {
		t.Fatal("spec.additionalPodMetadata.labels is absent; the pod would keep whatever the template says")
	}
	if got["hermes.profile"] != "eng" {
		t.Fatalf("hermes.profile = %v, want eng", got["hermes.profile"])
	}
	if _, ok := got["byre.io/identity-ref"]; ok {
		t.Fatal("byre.io/identity-ref was sent as pod metadata; the controller's label-domain allowlist rejects it")
	}
	if _, ok := got["empty"]; ok {
		t.Fatal("an empty label value was sent; Kubernetes rejects it")
	}
}

func TestWarmClaimCarriesNoIdentityPodMetadata(t *testing.T) {
	cfg := claimConfig()
	cfg.IdentityLabels = func(string) map[string]string {
		return map[string]string{"hermes.profile": "eng"}
	}
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-warm01", "")
	if got := claimPodLabels(t, obj); got != nil {
		t.Fatalf("warm claim carries pod metadata %v; a pooled pod exists before its identity is known", got)
	}
}

func TestClaimWithoutConfiguredLabelsOmitsPodMetadata(t *testing.T) {
	cfg := claimConfig()
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-nolabel01", "some-fingerprint")
	if _, found, _ := unstructured.NestedMap(obj.Object, "spec", "additionalPodMetadata"); found {
		t.Fatal("additionalPodMetadata was written with no labels configured; the claim should be byte-identical to before")
	}
}
