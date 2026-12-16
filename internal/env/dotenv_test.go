package env

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadIfUnset(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "# comment\nGRAFT_TEST_NEW=\"from_dotenv\"\nGRAFT_TEST_EXISTING='should_not_override'\nINVALID_LINE\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GRAFT_TEST_NEW", "")
	t.Setenv("GRAFT_TEST_EXISTING", "from_shell")

	LoadIfUnset(envPath)

	if got := os.Getenv("GRAFT_TEST_NEW"); got != "from_dotenv" {
		t.Fatalf("GRAFT_TEST_NEW = %q, want %q", got, "from_dotenv")
	}
	if got := os.Getenv("GRAFT_TEST_EXISTING"); got != "from_shell" {
		t.Fatalf("已设置的外部环境变量不应被 .env 覆盖: got=%q, want=%q", got, "from_shell")
	}

	// 文件不存在时应静默忽略，不 panic
	LoadIfUnset(filepath.Join(dir, "missing.env"))
}
