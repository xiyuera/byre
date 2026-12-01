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

func claimPodAnnotations(t *testing.T, obj *unstructured.Unstructured) map[string]interface{} {
	t.Helper()
	ann, found, err := unstructured.NestedMap(obj.Object, "spec", "additionalPodMetadata", "annotations")
	if err != nil {
		t.Fatalf("read additionalPodMetadata.annotations: %v", err)
	}
	if !found {
		return nil
	}
	return ann
}

func TestClaimCarriesIdentityLabelsInPodMetadata(t *testing.T) {
	cfg := claimConfig()
	cfg.IdentityLabels = func(string) map[string]string {
		return map[string]string{
			"sandbox.users.io/hermes.profile": "eng",
			"byre.io/identity-ref":            "should-not-be-sent", // reserved; not in the controller's allowlist
			"empty":                           "",
		}
	}
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-test01", "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE")
	got := claimPodLabels(t, obj)
	if got == nil {
		t.Fatal("spec.additionalPodMetadata.labels is absent; the pod would keep whatever the template says")
	}
	if got["sandbox.users.io/hermes.profile"] != "eng" {
		t.Fatalf("sandbox.users.io/hermes.profile = %v, want eng", got["sandbox.users.io/hermes.profile"])
	}
	if _, ok := got["byre.io/identity-ref"]; ok {
		t.Fatal("byre.io/identity-ref was sent as pod metadata; the controller's label-domain allowlist rejects it")
	}
	if _, ok := got["empty"]; ok {
		t.Fatal("an empty label value was sent; Kubernetes rejects it")
	}
}

// The identity is delivered twice on purpose: the label has to be namespaced for the controller, the
// annotation may keep the exact key operators grep for. config.Load is what guarantees the label key is
// acceptable; this test pins that both arrive in one claim.
func TestClaimCarriesIdentityAnnotationsInPodMetadata(t *testing.T) {
	cfg := claimConfig()
	cfg.IdentityLabels = func(string) map[string]string {
		return map[string]string{"sandbox.users.io/hermes.profile": "eng"}
	}
	cfg.IdentityAnnotations = func(string) map[string]string {
		return map[string]string{"hermes.profile": "eng", "byre.io/identity": "not-ours-to-write"}
	}
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-test02", "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE")
	got := claimPodAnnotations(t, obj)
	if got == nil {
		t.Fatal("spec.additionalPodMetadata.annotations is absent")
	}
	if got["hermes.profile"] != "eng" {
		t.Fatalf("hermes.profile annotation = %v, want eng", got["hermes.profile"])
	}
	if _, ok := got["byre.io/identity"]; ok {
		t.Fatal("a byre.io annotation was sent; byre's own keys on the claim are not pod metadata")
	}
	if claimPodLabels(t, obj)["sandbox.users.io/hermes.profile"] != "eng" {
		t.Fatal("the label was dropped when the annotation was added")
	}
}

func TestClaimWithAnnotationsOnlyOmitsLabels(t *testing.T) {
	cfg := claimConfig()
	cfg.IdentityAnnotations = func(string) map[string]string {
		return map[string]string{"hermes.profile": "eng"}
	}
	k, _ := claimDyn(t, &cfg)

	obj := k.claimObject("byre-test03", "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE")
	meta, found, _ := unstructured.NestedMap(obj.Object, "spec", "additionalPodMetadata")
	if !found {
		t.Fatal("additionalPodMetadata is absent; the annotation never reaches the pod")
	}
	if _, ok := meta["labels"]; ok {
		t.Fatalf("labels were written with none configured: %v", meta)
	}
	if claimPodAnnotations(t, obj)["hermes.profile"] != "eng" {
		t.Fatalf("annotation missing: %v", meta)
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
