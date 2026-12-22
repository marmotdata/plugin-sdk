//go:build linux || darwin

package plugintest

import (
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ownGroup puts the host and the plugin it starts in one process group of their own, so a test can reach both.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

func TestPausedHostKeepsThePlugin(t *testing.T) {
	t.Parallel()
	cmd, host, plugin, _ := startHost(t, callIsSlow)
	require.NoError(t, cmd.Process.Signal(syscall.SIGSTOP))
	plugin.expectAlive(t, 2*aliveFor)
	require.NoError(t, cmd.Process.Signal(syscall.SIGCONT))
	host.expect(t, eventHostAnswered, startTimeout)
	kill(t, cmd)
	plugin.expect(t, eventMainReturned, 5*time.Second)
	plugin.expectGone(t, 5*time.Second)
}

// A pause of the plugin itself is what a suspended machine looks like to it: time passes and nothing else changes.
func TestPausedPluginAndHostCarryOn(t *testing.T) {
	t.Parallel()
	cmd, host, plugin, _ := startHost(t, callIsSlow)
	require.NoError(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGSTOP))
	time.Sleep(2 * aliveFor)
	require.NoError(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGCONT))
	host.expect(t, eventHostAnswered, startTimeout)
	plugin.expectAlive(t, aliveFor)
}
