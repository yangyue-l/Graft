package tools

import (
	"context"
	"reflect"
	"testing"
)

// TestBuildShellCommand 验证跨平台 shell 子进程命令构造逻辑。
func TestBuildShellCommand(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		command  string
		wantArgs []string
	}{
		{
			name:     "Windows 使用 powershell",
			goos:     "windows",
			command:  "go version",
			wantArgs: []string{"powershell", "-NoProfile", "-Command", "go version"},
		},
		{
			name:     "Linux 使用 sh -c",
			goos:     "linux",
			command:  "go test ./...",
			wantArgs: []string{"sh", "-c", "go test ./..."},
		},
		{
			name:     "macOS (darwin) 使用 sh -c",
			goos:     "darwin",
			command:  "echo hello",
			wantArgs: []string{"sh", "-c", "echo hello"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := buildShellCommand(context.Background(), tc.goos, tc.command)
			if !reflect.DeepEqual(cmd.Args, tc.wantArgs) {
				t.Fatalf("buildShellCommand(%q, %q).Args = %v, want %v", tc.goos, tc.command, cmd.Args, tc.wantArgs)
			}
		})
	}
}
