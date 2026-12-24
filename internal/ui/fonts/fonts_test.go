package fonts

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRegisterInterTight(t *testing.T) {
	if err := Register(); err != nil {
		t.Fatalf("Register() failed: %v", err)
	}
	// Idempotent repeat call.
	if err := Register(); err != nil {
		t.Fatalf("second Register() failed: %v", err)
	}

	found := false
	for _, fam := range ui.FontFamilies() {
		if fam.Name == Family {
			found = true
			if !fam.Registered {
				t.Errorf("font family %q found, but Registered=false", Family)
			}
			break
		}
	}
	if !found {
		t.Fatalf("registered font family %q not found in ui.FontFamilies()", Family)
	}
}
