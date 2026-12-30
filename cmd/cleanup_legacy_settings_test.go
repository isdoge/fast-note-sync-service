package cmd

import (
	"bytes"
	"os"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/stretchr/testify/require"
)

func TestCleanupLegacySettingsWorkingDir(t *testing.T) {
	before, err := os.Getwd()
	require.NoError(t, err)
	root := t.TempDir()
	for _, flag := range []string{"-d", "--dir"} {
		called := false
		cmd := newLegacySettingsCommand(func(path string, opts dao.LegacySettingCleanupOptions) error {
			called = true
			cwd, err := os.Stat(".")
			require.NoError(t, err)
			want, err := os.Stat(root)
			require.NoError(t, err)
			require.True(t, os.SameFile(want, cwd))
			require.Empty(t, path)
			return nil
		})
		cmd.SetArgs([]string{flag, root, "--dry-run", "--pattern", "x"})
		require.NoError(t, cmd.Execute())
		require.True(t, called)
		after, err := os.Getwd()
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
}

// 只执行参数解析，隔离配置文件和数据库初始化。
func TestCleanupLegacySettingsCLI(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want *dao.LegacySettingCleanupOptions
	}{
		{"missing pattern", []string{"--dry-run"}, nil},
		{"missing backup", []string{"--pattern", "x"}, nil},
		{"positional vault", []string{"--pattern", "x", "--backup", "b", "v"}, nil},
		{"empty vault", []string{"--pattern", "x", "--backup", "b", "--vault="}, nil},
		{"duplicate vault", []string{"--pattern", "x", "--backup", "b", "--vault=a", "--vault=b"}, nil},
		{"preview", []string{"--pattern", "a{1,3}", "--pattern", "b", "--dry-run"}, &dao.LegacySettingCleanupOptions{Patterns: []string{"a{1,3}", "b"}, DryRun: true}},
		{"backup", []string{"--pattern", "x", "--vault=v", "--backup", "b", "--include-deleted"}, &dao.LegacySettingCleanupOptions{Patterns: []string{"x"}, Vault: "v", BackupPath: "b", IncludeDeleted: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got *dao.LegacySettingCleanupOptions
			cmd := newLegacySettingsCommand(func(path string, opts dao.LegacySettingCleanupOptions) error {
				require.Equal(t, "isolated.yaml", path)
				got = &opts
				return nil
			})
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(append([]string{"-c", "isolated.yaml"}, tc.args...))
			err := cmd.Execute()
			if tc.want == nil {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, got)
		})
	}
}
