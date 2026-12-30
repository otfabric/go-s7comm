//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Multi-arch index digests for s7comm-interop v0.10.0.
const (
	defaultNativeImage = "ghcr.io/otfabric/s7comm-interop-native@sha256:6d991a5d72c42a5b69d4b432e0b44e3b9637094c41b4b4ad610afaf4bcc08e3d"
	defaultPythonImage = "ghcr.io/otfabric/s7comm-interop-python@sha256:19008ac7c99848bfd53673dc186989f17ed9c0f652b9139c591588156a9f45f2"
)

type serverEndpoint struct {
	Name         string
	HostPort     int
	ImageEnv     string
	DefaultImage string
	Env          []string // of the container, besides the contract's
	container    string
}

// otfabric is go-s7comm's own server, as s7comm-interop publishes it
// (ghcr.io/otfabric/s7comm-interop-otfabric). It is not a reference: it runs
// only when SNAP_INTEROP_OTFABRIC_IMAGE names an image, and what it shows is
// compatibility between this commit's client and a released server of this
// library, not independent verification.
const otfabric = "otfabric"

// pythonStock is the python image with python-snap7's own handlers for Read Var
// and Write Var. As "python", the harness's adapter answers them, aligned with
// Snap7: only a result of pythonStock is evidence for python-snap7 by itself.
const pythonStock = "python-stock"

// selectedServers returns the servers to run: the two references, plus
// otfabric when SNAP_INTEROP_OTFABRIC_IMAGE is set, restricted to the
// comma-separated names in SNAP_INTEROP_SERVERS when that is set.
func selectedServers(t *testing.T) []serverEndpoint {
	t.Helper()
	all := defaultServers()
	if image := os.Getenv("SNAP_INTEROP_OTFABRIC_IMAGE"); image != "" {
		all = append(all, serverEndpoint{Name: otfabric, HostPort: 3102, ImageEnv: "SNAP_INTEROP_OTFABRIC_IMAGE", DefaultImage: image})
	}
	only := os.Getenv("SNAP_INTEROP_SERVERS")
	if only == "" {
		return all
	}
	var out []serverEndpoint
	for _, name := range strings.Split(only, ",") {
		found := false
		for _, s := range all {
			if s.Name == strings.TrimSpace(name) {
				out = append(out, s)
				found = true
			}
		}
		if !found {
			t.Fatalf("SNAP_INTEROP_SERVERS: no server %q (otfabric needs SNAP_INTEROP_OTFABRIC_IMAGE)", name)
		}
	}
	return out
}

func defaultServers() []serverEndpoint {
	return []serverEndpoint{
		{
			Name:         "native",
			HostPort:     1102,
			ImageEnv:     "SNAP_INTEROP_NATIVE_IMAGE",
			DefaultImage: defaultNativeImage,
		},
		{
			Name:         "python",
			HostPort:     2102,
			ImageEnv:     "SNAP_INTEROP_PYTHON_IMAGE",
			DefaultImage: defaultPythonImage,
		},
		{
			Name:         pythonStock,
			HostPort:     2103,
			ImageEnv:     "SNAP_INTEROP_PYTHON_IMAGE",
			DefaultImage: defaultPythonImage,
			Env:          []string{"SNAP_INTEROP_PYTHON_SERVER=stock"},
		},
	}
}

type harness struct {
	managed     bool
	fixturesDir string
	servers     []serverEndpoint
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	managed := os.Getenv("SNAP_INTEROP_MANAGED") != "0"
	dir, err := filepath.Abs(filepath.Join("testdata", "fixtures"))
	if err != nil {
		t.Fatalf("fixtures dir: %v", err)
	}
	h := &harness{
		managed:     managed,
		fixturesDir: dir,
		servers:     selectedServers(t),
	}
	for i := range h.servers {
		// SNAP_INTEROP_NATIVE_ADDR, SNAP_INTEROP_PYTHON_ADDR, SNAP_INTEROP_PYTHON_STOCK_ADDR, SNAP_INTEROP_OTFABRIC_ADDR
		if addr := os.Getenv("SNAP_INTEROP_" + strings.ToUpper(strings.ReplaceAll(h.servers[i].Name, "-", "_")) + "_ADDR"); addr != "" {
			h.servers[i].HostPort = mustHostPort(t, addr)
		}
	}
	if managed {
		if _, err := exec.LookPath("docker"); err != nil {
			// make interop and the Interop workflow set SNAP_INTEROP_REQUIRE_DOCKER=1:
			// there the matrix must run, so a host without Docker fails instead of skipping.
			if os.Getenv("SNAP_INTEROP_REQUIRE_DOCKER") == "1" {
				t.Fatalf("docker not available and SNAP_INTEROP_REQUIRE_DOCKER=1: %v", err)
			}
			t.Skip("docker not available; set SNAP_INTEROP_MANAGED=0 to use external servers, or SNAP_INTEROP_REQUIRE_DOCKER=1 to fail instead of skipping")
		}
		for i := range h.servers {
			img := getenv(h.servers[i].ImageEnv, h.servers[i].DefaultImage)
			if err := dockerPull(img); err != nil {
				t.Fatalf("docker pull %s: %v", img, err)
			}
		}
		t.Cleanup(func() { h.stopAll() })
	}
	return h
}

func (h *harness) restartWithFixture(t *testing.T, fixtureFile string) {
	t.Helper()
	if !h.managed {
		return
	}
	h.stopAll()
	for i := range h.servers {
		srv := &h.servers[i]
		img := getenv(srv.ImageEnv, srv.DefaultImage)
		name := fmt.Sprintf("go-s7comm-interop-%s-%d", srv.Name, time.Now().UnixNano())
		args := []string{
			"run", "-d", "--rm",
			"--name", name,
			"-p", fmt.Sprintf("%d:102", srv.HostPort),
			"-v", h.fixturesDir + ":/fixtures:ro",
			"-e", "SNAP_INTEROP_FIXTURE=/fixtures/" + fixtureFile,
			"-e", "SNAP_INTEROP_LISTEN_ADDRESS=0.0.0.0",
			"-e", "SNAP_INTEROP_PORT=102",
			"-e", "SNAP_INTEROP_LOG_FORMAT=json",
			"-e", "SNAP_INTEROP_STATE_PATH=/run/snap-interop/state.json",
			"--read-only",
			"--tmpfs", "/tmp",
			"--tmpfs", "/run/snap-interop:uid=10001,gid=10001,mode=0755",
			"--cap-drop", "ALL",
			"--cap-add", "NET_BIND_SERVICE",
			"--security-opt", "no-new-privileges:true",
		}
		for _, e := range srv.Env {
			args = append(args, "-e", e)
		}
		args = append(args, img)
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker run %s: %v\n%s", srv.Name, err, out)
		}
		srv.container = name // not the output: a warning about the platform is in it too
	}
	for _, srv := range h.servers {
		if err := waitS7Ready("127.0.0.1", srv.HostPort, 30*time.Second); err != nil {
			logs := h.containerLogs(srv)
			t.Fatalf("%s not ready on port %d: %v\n%s", srv.Name, srv.HostPort, err, logs)
		}
	}
}

func (h *harness) stopAll() {
	for i := range h.servers {
		srv := &h.servers[i]
		if srv.container == "" {
			continue
		}
		_ = exec.Command("docker", "rm", "-f", srv.container).Run()
		srv.container = ""
	}
}

func (h *harness) containerLogs(srv serverEndpoint) string {
	if srv.container == "" {
		return ""
	}
	out, err := exec.Command("docker", "logs", "--tail", "80", srv.container).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("docker logs: %v", err)
	}
	return string(out)
}

// dockerPull pulls image. When the pull fails but the image exists locally
// (a local build, such as make -f own/go-s7comm/Makefile image in
// s7comm-interop), the local image is used.
func dockerPull(image string) error {
	cmd := exec.Command("docker", "pull", image)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err != nil && exec.Command("docker", "image", "inspect", image).Run() == nil {
		return nil
	}
	return err
}

// waitS7Ready dials a full COTP+S7 setup. Bare TCP probes poison the Python adapter
// ("Connection closed by peer" during ISO accept).
func waitS7Ready(host string, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c := newClient(host, port, 0, 2)
		err := c.Connect(ctx)
		_ = c.Close()
		cancel()
		if err == nil {
			return nil
		}
		last = err
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for S7 on %s:%d: %v", host, port, last)
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func mustHostPort(t *testing.T, addr string) int {
	t.Helper()
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("invalid addr %q: %v", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("invalid port in %q: %v", addr, err)
	}
	return port
}
