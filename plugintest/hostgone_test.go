package plugintest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

// The tests in this file run the test binary again as a host and as a plugin, so a host can be killed for real and the same binary runs on every system without a Go toolchain.
const (
	roleEnv     = "PLUGINSDK_TEST_ROLE"
	hostEnv     = "PLUGINSDK_TEST_HOST_REPORT"
	pluginEnv   = "PLUGINSDK_TEST_PLUGIN_REPORT"
	callEnv     = "PLUGINSDK_TEST_CALL"
	brokeredEnv = "PLUGINSDK_TEST_BROKERED"
	killEnv     = "PLUGINSDK_TEST_KILL"
)

// Every event a plugin or its host reports to the test.
const (
	eventStarted      = "plugin started"
	eventCallStarted  = "call started"
	eventCallStopped  = "call stopped"
	eventMainReturned = "main returned"
	eventHostOpened   = "host opened the plugin"
	eventHostAnswered = "host got its answer"
	eventHostKilled   = "host killed the plugin"
)

// What the plugin does when it is asked to discover.
const (
	callObeys   = "obeys its context"
	callIgnores = "ignores its context"
	callIsSlow  = "takes four seconds"
)

// aliveFor is long enough for a plugin to have checked on its host several times.
const aliveFor = 4 * time.Second

const startTimeout = 30 * time.Second

// realStderr is what a logging library that took os.Stderr at start-up writes to, before go-plugin replaces it.
var realStderr = os.Stderr

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case "host":
		runTestHost()
	case "plugin":
		runTestPlugin()
	default:
		os.Exit(m.Run())
	}
}

func dialReport(env string) func(string) {
	conn, err := net.Dial("tcp", os.Getenv(env)) //nolint:gosec // G704: the address the test gave its own child process
	if err != nil {
		panic(err)
	}
	return func(event string) { _, _ = fmt.Fprintln(conn, event) }
}

func runTestHost() {
	report := dialReport(hostEnv)
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	sum, err := pluginsdk.HashBinary(self)
	if err != nil {
		panic(err)
	}
	opts := pluginsdk.OpenOptions{Env: withEnv(os.Environ(), roleEnv+"=plugin")}
	if os.Getenv(brokeredEnv) != "" {
		opts.DialHandler = func(context.Context, string, int) (net.Conn, error) { return nil, io.ErrClosedPipe }
	}
	process, err := pluginsdk.OpenWithOptions(self, sum, nil, opts)
	if err != nil {
		panic(err)
	}
	report(eventHostOpened)
	if os.Getenv(killEnv) != "" {
		time.AfterFunc(time.Second, func() {
			process.Kill()
			report(eventHostKilled)
		})
	}
	if call := os.Getenv(callEnv); call != "" {
		if _, err := process.Source.Discover(context.Background(), pluginsdk.RawConfig{"call": call}); err == nil {
			report(eventHostAnswered)
		}
	}
	select {}
}

type hostGoneSource struct{ report func(string) }

func runTestPlugin() {
	report := dialReport(pluginEnv)
	report(eventStarted)
	pluginsdk.Serve(&pluginsdk.ServeConfig{Meta: pluginsdk.Meta{ID: "hostgone", Name: "Host gone"}, Source: &hostGoneSource{report: report}})
	report(eventMainReturned)
}

func (s *hostGoneSource) Validate(raw pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	return raw, nil
}

func (s *hostGoneSource) Discover(ctx context.Context, raw pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	s.report(eventCallStarted)
	switch raw["call"] {
	case callObeys:
		<-ctx.Done()
		// A call that logs as it stops must still get to finish, though nobody reads the log any more.
		_, _ = fmt.Fprintln(realStderr, "stopping")
		time.Sleep(500 * time.Millisecond)
		s.report(eventCallStopped)
		return nil, ctx.Err()
	case callIgnores:
		select {}
	case callIsSlow:
		time.Sleep(aliveFor)
	}
	return &pluginsdk.DiscoveryResult{}, nil
}

func withEnv(env []string, add ...string) []string {
	return append(append([]string{}, env...), add...)
}

// watched receives the events of one process and learns that it is gone when the kernel closes its connection.
type watched struct {
	events chan string
	addr   string
}

func watchProcess(t *testing.T) *watched {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	w := &watched{events: make(chan string, 16), addr: listener.Addr().String()}
	go func() {
		defer close(w.events)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for scanner := bufio.NewScanner(conn); scanner.Scan(); {
			w.events <- scanner.Text()
		}
	}()
	return w
}

func (w *watched) expect(t *testing.T, event string, within time.Duration) {
	t.Helper()
	select {
	case got, ok := <-w.events:
		require.True(t, ok, "the process ended before %q", event)
		require.Equal(t, event, got)
	case <-time.After(within):
		require.FailNow(t, "timed out", "waiting for %q", event)
	}
}

func (w *watched) expectGone(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case got, ok := <-w.events:
		require.False(t, ok, "expected the process to end but it reported %q", got)
	case <-time.After(within):
		require.FailNow(t, "the process is still running", "after %s", within)
	}
}

func (w *watched) expectAlive(t *testing.T, period time.Duration) {
	t.Helper()
	select {
	case got, ok := <-w.events:
		require.Failf(t, "expected a running, silent process", "event %q, still running %v", got, ok)
	case <-time.After(period):
	}
}

func selfCommand(t *testing.T, env ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(self)
	cmd.Env = withEnv(os.Environ(), env...)
	return cmd
}

// startHost starts a host that opens the plugin and makes the given call, and returns once the plugin is ready for the host to die. The directory is where the plugin makes its socket file.
func startHost(t *testing.T, call string, env ...string) (cmd *exec.Cmd, host, plugin *watched, tmp string) {
	t.Helper()
	// Not t.TempDir, whose long path leaves no room for a Unix socket name on macOS.
	tmp, err := os.MkdirTemp("", "hg")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	host, plugin = watchProcess(t), watchProcess(t)
	cmd = selfCommand(t, append(env, roleEnv+"=host", hostEnv+"="+host.addr, pluginEnv+"="+plugin.addr, callEnv+"="+call, "TMPDIR="+tmp)...)
	ownGroup(cmd)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { killGroup(cmd); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	plugin.expect(t, eventStarted, startTimeout)
	host.expect(t, eventHostOpened, startTimeout)
	if call != "" {
		plugin.expect(t, eventCallStarted, startTimeout)
	}
	return cmd, host, plugin, tmp
}

func kill(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	// SIGKILL, or TerminateProcess on Windows, so the host runs nothing of its own on the way out.
	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
}

// eachConnection runs a test for a plugin its host reaches directly and for one in brokered mode, whose single connection carries everything.
func eachConnection(t *testing.T, test func(t *testing.T, env ...string)) {
	t.Run("direct", func(t *testing.T) { t.Parallel(); test(t) })
	t.Run("brokered", func(t *testing.T) { t.Parallel(); test(t, brokeredEnv+"=1") })
}

func TestPluginExitsWhenItsHostIsKilled(t *testing.T) {
	t.Parallel()
	eachConnection(t, func(t *testing.T, env ...string) {
		host, _, plugin, tmp := startHost(t, "", env...)
		kill(t, host)
		plugin.expect(t, eventMainReturned, 5*time.Second)
		plugin.expectGone(t, 5*time.Second)
		if len(env) == 0 { // go-plugin leaves the socket file of a multiplexed plugin behind however it stops.
			left, err := os.ReadDir(tmp)
			require.NoError(t, err)
			assert.Empty(t, left, "the plugin removes its socket file")
		}
	})
}

func TestCallInFlightIsCancelledBeforeThePluginExits(t *testing.T) {
	t.Parallel()
	eachConnection(t, func(t *testing.T, env ...string) {
		host, _, plugin, _ := startHost(t, callObeys, env...)
		kill(t, host)
		plugin.expect(t, eventCallStopped, 5*time.Second)
		plugin.expect(t, eventMainReturned, 5*time.Second)
		plugin.expectGone(t, 5*time.Second)
	})
}

func TestCallThatIgnoresItsContextDoesNotKeepThePlugin(t *testing.T) {
	t.Parallel()
	eachConnection(t, func(t *testing.T, env ...string) {
		host, _, plugin, _ := startHost(t, callIgnores, env...)
		kill(t, host)
		plugin.expectAlive(t, 3*time.Second)
		plugin.expect(t, eventMainReturned, 7*time.Second)
		plugin.expectGone(t, 5*time.Second)
	})
}

// A host that asks the plugin to stop while a call is running gets what it always got: no grace period for the call.
func TestKillDoesNotWaitForACall(t *testing.T) {
	t.Parallel()
	eachConnection(t, func(t *testing.T, env ...string) {
		_, host, plugin, _ := startHost(t, callIgnores, append(env, killEnv+"=1")...)
		plugin.expect(t, eventMainReturned, 4*time.Second)
		plugin.expectGone(t, 5*time.Second)
		host.expect(t, eventHostKilled, 5*time.Second)
	})
}

func TestLongCallAndIdleHostKeepThePlugin(t *testing.T) {
	t.Parallel()
	_, host, plugin, _ := startHost(t, callIsSlow)
	host.expect(t, eventHostAnswered, 2*aliveFor)
	plugin.expectAlive(t, aliveFor)
}

// pipedPlugin is a plugin started without a host, with its output going to pipes this test reads.
type pipedPlugin struct {
	*watched
	stdout, stderr *os.File
	line           string
}

func startPiped(t *testing.T, env ...string) *pipedPlugin {
	t.Helper()
	p := &pipedPlugin{watched: watchProcess(t)}
	cmd := selfCommand(t, append(env, roleEnv+"=plugin", pluginEnv+"="+p.addr, pluginsdk.Handshake.MagicCookieKey+"="+pluginsdk.Handshake.MagicCookieValue)...)
	var outW, errW *os.File
	var err error
	p.stdout, outW, err = os.Pipe()
	require.NoError(t, err)
	p.stderr, errW, err = os.Pipe()
	require.NoError(t, err)
	cmd.Stdout, cmd.Stderr = outW, errW
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); _ = p.stdout.Close(); _ = p.stderr.Close() })
	require.NoError(t, outW.Close())
	require.NoError(t, errW.Close())
	p.expect(t, eventStarted, startTimeout)
	p.line, err = bufio.NewReader(p.stdout).ReadString('\n')
	require.NoError(t, err)
	return p
}

const likeAHost = "PLUGIN_PROTOCOL_VERSIONS=1"

func TestPluginExitsWhenItsHostDiesBeforeConnecting(t *testing.T) {
	t.Parallel()
	p := startPiped(t, likeAHost)
	require.NoError(t, p.stdout.Close())
	p.expectAlive(t, aliveFor) // One pipe still has a reader, so the host may well be there.
	require.NoError(t, p.stderr.Close())
	p.expect(t, eventMainReturned, 5*time.Second)
	p.expectGone(t, 5*time.Second)
}

func TestPluginStartedByHandIsLeftAlone(t *testing.T) {
	t.Parallel()
	p := startPiped(t)
	require.NoError(t, p.stdout.Close())
	require.NoError(t, p.stderr.Close())
	p.expectAlive(t, aliveFor)
}

func TestPluginWithoutPipesIsLeftAlone(t *testing.T) {
	t.Parallel()
	w := watchProcess(t)
	cmd := selfCommand(t, roleEnv+"=plugin", pluginEnv+"="+w.addr, likeAHost, pluginsdk.Handshake.MagicCookieKey+"="+pluginsdk.Handshake.MagicCookieValue)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	w.expect(t, eventStarted, startTimeout)
	w.expectAlive(t, aliveFor)
}

func TestConnectionFromAnotherProcessKeepsThePlugin(t *testing.T) {
	t.Parallel()
	p := startPiped(t, likeAHost)
	parts := strings.Split(strings.TrimSpace(p.line), "|")
	require.GreaterOrEqual(t, len(parts), 4, "handshake line %q", p.line)
	target := "passthrough:///" + parts[3]
	if parts[2] == "unix" {
		target = "unix:" + parts[3]
	}
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.Connect()
	require.Eventually(t, func() bool { return conn.GetState() == connectivity.Ready }, startTimeout, 10*time.Millisecond)
	require.NoError(t, p.stdout.Close())
	require.NoError(t, p.stderr.Close())
	p.expectAlive(t, aliveFor)
	require.NoError(t, conn.Close())
	p.expect(t, eventMainReturned, 5*time.Second)
	p.expectGone(t, 5*time.Second)
}
