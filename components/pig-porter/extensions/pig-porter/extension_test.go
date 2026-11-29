package porter

import (
	"testing"
)

func TestExtensionRegistersPorterTools(t *testing.T) {
	ext := Extension()
	if ext == nil {
		t.Fatal("Extension() returned nil")
	}
	deps := DefaultDeps("")
	if deps.NewSandbox == nil || deps.NewMockLLM == nil || deps.VerifyAllowlist == nil || deps.NewTernDriver == nil {
		t.Fatalf("DefaultDeps missing required factories: %+v", deps)
	}
}
