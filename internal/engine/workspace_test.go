package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerificationProtectsPrivateConfiguration(t *testing.T) {
	if os.Getenv("RELAY_SANDBOX_TEST") != "1" {
		t.Skip("requires installed OS sandbox")
	}
	cwd := t.TempDir()
	private := filepath.Join(cwd, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "credentials"), []byte("PRIVATE_FIXTURE"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := WithVerificationProtection(context.Background(), private)
	result, err := workspaceVerify(ctx, cwd, "worker", "cat private/credentials")
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode == 0 || strings.Contains(result.Output, "PRIVATE_FIXTURE") {
		t.Fatal("verification exposed private configuration")
	}
}
