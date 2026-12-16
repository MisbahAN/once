package playbooks

import "testing"

func TestLoad(t *testing.T) {
	pbs, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(pbs) != len(Names) || pbs["rotate"].Step("revoke_key") == nil || pbs["fix"].Step("check_ci").OnUnknown == nil {
		t.Fatalf("loaded %v", pbs)
	}
}
