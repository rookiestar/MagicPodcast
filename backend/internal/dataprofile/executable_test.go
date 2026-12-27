package dataprofile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Simulate a forked sibling retaining a writable descriptor after the
// copying goroutine closed its own handle.
func TestBackendExecutableBusyAtStart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux executable write exclusion")
	}
	project := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(project, "backend"), 0o700))
	c := Controller{ProjectDir: project, ProfileHome: t.TempDir(), Timeout: 2 * time.Second}
	path := filepath.Join(c.ProfileHome, "true")
	source, err := filepath.EvalSymlinks("/bin/true")
	require.NoError(t, err)
	require.NoError(t, copyRegularFile(source, path, 0o700))
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer writer.Close()
	holder := exec.Command("/bin/cat")
	holder.ExtraFiles = []*os.File{writer}
	input, err := holder.StdinPipe()
	require.NoError(t, err)
	defer input.Close()
	require.NoError(t, holder.Start())
	defer func() {
		if holder.ProcessState == nil {
			_ = holder.Process.Kill()
			_ = holder.Wait()
		}
	}()
	require.NoError(t, writer.Close())

	_, err = c.start(context.Background(), RuntimeState{}, []string{path})
	require.ErrorContains(t, err, "start managed backend")
	require.ErrorIs(t, err, syscall.ETXTBSY)
	t.Logf("held writer: %v", err)
	require.NoError(t, input.Close())
	require.NoError(t, holder.Wait())
	require.NoError(t, exec.Command(path).Run())
}

func TestBackendExitBeforeReadiness(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(project, "backend"), 0o700))
	port, err := FreeLoopbackPort()
	require.NoError(t, err)
	c := Controller{ProjectDir: project, ProfileHome: t.TempDir(), Timeout: 2 * time.Second, Port: port}
	_, err = c.start(t.Context(), RuntimeState{Port: port}, failingTestCommand(t))
	require.ErrorContains(t, err, "managed backend exited before readiness")
	require.NotErrorIs(t, err, syscall.ETXTBSY)
	require.NoFileExists(t, c.statePath())
}

func TestBackendExecutablePublishedWithoutReopeningForWrite(t *testing.T) {
	c := withSharedTestBackend(t, Controller{ProfileHome: t.TempDir()})
	command, err := c.prepareBackend(t.Context(), "isolated")
	require.NoError(t, err)
	src, err := os.Stat(sharedBackendPath)
	require.NoError(t, err)
	dst, err := os.Lstat(command[0])
	require.NoError(t, err)
	require.True(t, os.SameFile(src, dst))
	require.NoError(t, os.Remove(command[0]))
	require.FileExists(t, sharedBackendPath)
}
