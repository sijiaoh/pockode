package startup

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/internal/lanaddr"
)

func found(name string) agent.BinaryStatus {
	return agent.BinaryStatus{Name: name}
}

func missing(name string) agent.BinaryStatus {
	return agent.BinaryStatus{Name: name, Err: errors.New("not found")}
}

// noColor keeps the assertions on the text itself. colorsEnabled() is already
// false under `go test` (stdout is a pipe, not a terminal), but pinning it
// makes that independent of how the tests are run.
func noColor(t *testing.T) {
	t.Helper()
	prev := noColorSet
	noColorSet = true
	t.Cleanup(func() { noColorSet = prev })
}

func TestAgentLines(t *testing.T) {
	tests := []struct {
		name    string
		agents  []agent.BinaryStatus
		want    []string
		notWant []string
	}{
		{
			name:   "nothing to report stays off the banner",
			agents: nil,
		},
		{
			// Every start prints this, so all-well has to be skimmable: one
			// line, no advice, nothing that reads as a problem.
			name:   "all found is one quiet line",
			agents: []agent.BinaryStatus{found("claude"), found("codex")},
			want:   []string{"▸ Agents claude  codex"},
		},
		{
			name:    "one missing is noted without a warning",
			agents:  []agent.BinaryStatus{found("claude"), missing("codex")},
			want:    []string{"▸ Agents claude  codex (not found)"},
			notWant: []string{"⚠"},
		},
		{
			// No CLI at all means no session can run, which is worth the noise.
			name:   "none found warns and says what to do",
			agents: []agent.BinaryStatus{missing("claude"), missing("codex")},
			want: []string{
				"▸ Agents claude (not found)  codex (not found)",
				"⚠ No AI CLI found — sessions cannot start",
				"Install claude or codex, then restart pockode",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noColor(t)
			out := strings.Join(agentLines(tt.agents), "\n")
			if tt.agents == nil {
				if out != "" {
					t.Fatalf("expected no output, got:\n%s", out)
				}
				return
			}
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(out, notWant) {
					t.Errorf("unexpected %q in:\n%s", notWant, out)
				}
			}
		})
	}
}

// TestPrintBannerShowsAgents pins the wiring rather than the wording: the
// section is worth nothing if it never reaches the banner the user reads, and
// that is the one part the pure-function tests above cannot see.
func TestPrintBannerShowsAgents(t *testing.T) {
	// PrintBanner writes NoColor into package state and leaves it there, so
	// this restores it rather than deciding the color of every later test.
	noColor(t)

	out := captureStdout(t, func() {
		PrintBanner(BannerOptions{
			Version:  "test",
			LocalURL: "http://localhost:9870",
			Agents:   []agent.BinaryStatus{found("claude"), missing("codex")},
			NoColor:  true,
		})
	})

	if !strings.Contains(out, "▸ Agents claude  codex (not found)") {
		t.Errorf("the banner does not carry the agent section:\n%s", out)
	}
	// Its neighbours have to survive it.
	for _, want := range []string{"P O C K O D E", "▸ Local  http://localhost:9870"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// A guest's banner is the one it always was; a linked machine adds its account,
// a link the cloud no longer accepts says how to restore it, and an instance
// the cloud would not attach says so without pointing at a login that cannot
// help.
func TestPrintBannerShowsCloudAccount(t *testing.T) {
	tests := []struct {
		name    string
		opts    BannerOptions
		want    []string
		notWant []string
	}{
		{
			name:    "guest",
			notWant: []string{"Cloud", "pockode login"},
		},
		{
			name: "attached",
			opts: BannerOptions{CloudEmail: "alice@example.com"},
			want: []string{"▸ Cloud  alice@example.com"},
		},
		{
			name:    "invalid link",
			opts:    BannerOptions{CloudLinkInvalid: true},
			want:    []string{"⚠ This machine is no longer linked to your cloud account", "Run pockode login"},
			notWant: []string{"▸ Cloud"},
		},
		{
			name:    "not attached",
			opts:    BannerOptions{CloudNotAttached: true},
			want:    []string{"⚠ This instance could not be linked to your cloud account"},
			notWant: []string{"▸ Cloud", "pockode login", "no longer linked"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noColor(t)
			opts := tt.opts
			opts.LocalURL = "http://localhost:9870"
			opts.RemoteURL = "https://abc123.cloud.pockode.com"
			opts.NoColor = true
			out := captureStdout(t, func() { PrintBanner(opts) })
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(out, notWant) {
					t.Errorf("unexpected %q in:\n%s", notWant, out)
				}
			}
		})
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	prev := os.Stdout
	os.Stdout = w
	// Closing here too, so a panicking fn does not strand the reader goroutine
	// on a pipe that never ends. The second Close is a no-op error we ignore.
	defer func() {
		os.Stdout = prev
		_ = w.Close()
	}()

	done := make(chan string, 1)
	go func() {
		defer r.Close()
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()

	fn()
	w.Close()
	return <-done
}

// The warning is what a user acts on, so it has to survive a terminal that
// drops the color it is carried by.
func TestAgentLinesWarnsWithoutColor(t *testing.T) {
	noColor(t)
	got := agentLines([]agent.BinaryStatus{missing("claude")})
	if len(got) < 2 {
		t.Fatalf("expected the warning block, got %q", got)
	}
	if !strings.Contains(strings.Join(got, "\n"), "sessions cannot start") {
		t.Errorf("the warning does not survive without color:\n%s", strings.Join(got, "\n"))
	}
}

// The notice replaces the banner's Remote line for a user who has already read
// past it, so it has to say that the old URL is dead and what, if anything,
// takes its place.
func TestPrintRemoteURLChanged(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		want    []string
		notWant []string
	}{
		{
			name: "new URL comes with its QR code",
			url:  "https://def456.cloud.pockode.com",
			want: []string{"⚠ Remote URL changed", "▸ Remote https://def456.cloud.pockode.com", "Scan to connect"},
		},
		{
			name:    "no URL says remote access stopped and what to do",
			url:     "",
			want:    []string{"⚠ Remote access stopped", "Update pockode, then restart it"},
			notWant: []string{"▸ Remote", "Scan to connect"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noColor(t)
			out := captureStdout(t, func() { PrintRemoteURLChanged(tt.url) })
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(out, notWant) {
					t.Errorf("unexpected %q in:\n%s", notWant, out)
				}
			}
		})
	}
}

func addr(ip, iface string, kind lanaddr.Kind) lanaddr.Address {
	return lanaddr.Address{IP: netip.MustParseAddr(ip), Interface: iface, Kind: kind}
}

// The LAN rows are what a phone next to the machine types, so they carry the
// URL whole, keep lanaddr's order (the Connect panel's), and name each row the
// way the panel does. Plain HTTP is said once, after the rows, and only while
// a Local network row is listed.
func TestPrintBannerShowsLANURLs(t *testing.T) {
	wifi := addr("192.168.1.5", "en0", lanaddr.KindLAN)
	tailnet := addr("100.101.102.103", "utun4", lanaddr.KindTailscale)
	tests := []struct {
		name    string
		remote  string
		lan     *LANURLs
		want    []string // in this order
		notWant []string
	}{
		{
			name:    "dev mode leaves the LAN off",
			lan:     nil,
			notWant: []string{"▸ LAN", "plain HTTP"},
		},
		{
			name:    "no address to offer leaves the LAN off",
			lan:     &LANURLs{Port: 9870},
			notWant: []string{"▸ LAN", "plain HTTP"},
		},
		{
			name:   "addresses in the server's order under Remote, with the HTTP note",
			remote: "https://abc123.cloud.pockode.com",
			lan:    &LANURLs{Addresses: []lanaddr.Address{wifi, tailnet}, Port: 9870},
			want: []string{
				"▸ Remote https://abc123.cloud.pockode.com",
				"▸ LAN    http://192.168.1.5:9870  Local network (en0)",
				"         http://100.101.102.103:9870  Tailscale (utun4)",
				"Local network links use plain HTTP",
			},
		},
		{
			name: "without the relay the LAN follows Local",
			lan:  &LANURLs{Addresses: []lanaddr.Address{wifi}, Port: 9870},
			want: []string{
				"▸ Local  http://localhost:9870",
				"▸ LAN    http://192.168.1.5:9870  Local network (en0)",
			},
			notWant: []string{"▸ Remote"},
		},
		{
			name:    "a tailnet alone carries no HTTP note",
			lan:     &LANURLs{Addresses: []lanaddr.Address{tailnet}, Port: 9870},
			want:    []string{"▸ LAN    http://100.101.102.103:9870  Tailscale (utun4)"},
			notWant: []string{"plain HTTP"},
		},
		{
			name:    "a VPN alone carries no HTTP note",
			lan:     &LANURLs{Addresses: []lanaddr.Address{addr("10.8.0.2", "utun2", lanaddr.KindVPN)}, Port: 9870},
			want:    []string{"▸ LAN    http://10.8.0.2:9870  VPN (utun2)"},
			notWant: []string{"plain HTTP"},
		},
		{
			name:    "a failed read is said, not dropped",
			lan:     &LANURLs{Port: 9870, Err: errors.New("permission denied")},
			want:    []string{"▸ LAN    couldn't read this machine's network addresses: permission denied"},
			notWant: []string{"plain HTTP"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noColor(t)
			out := captureStdout(t, func() {
				PrintBanner(BannerOptions{
					LocalURL:  "http://localhost:9870",
					RemoteURL: tt.remote,
					LAN:       tt.lan,
					NoColor:   true,
				})
			})
			rest := out
			for _, want := range tt.want {
				i := strings.Index(rest, want)
				if i < 0 {
					t.Fatalf("missing %q, or out of order, in:\n%s", want, out)
				}
				rest = rest[i+len(want):]
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(out, notWant) {
					t.Errorf("unexpected %q in:\n%s", notWant, out)
				}
			}
		})
	}
}

// The QR code shows the Connect panel's first row: the remote URL while there
// is one, else the first LAN URL — named, since the code used to be Remote's —
// so a machine without the relay can still be scanned from a phone on its
// network.
func TestScanTarget(t *testing.T) {
	wifi := addr("192.168.1.5", "Wi-Fi", lanaddr.KindLAN)
	ethernet := addr("10.0.0.7", "Ethernet", lanaddr.KindLAN)
	tests := []struct {
		name        string
		opts        BannerOptions
		wantURL     string
		wantCaption string
	}{
		{
			name:        "remote leads",
			opts:        BannerOptions{RemoteURL: "https://abc123.cloud.pockode.com", LAN: &LANURLs{Addresses: []lanaddr.Address{wifi}, Port: 9870}},
			wantURL:     "https://abc123.cloud.pockode.com",
			wantCaption: "Scan to connect",
		},
		{
			name:        "without remote, the first LAN address, named",
			opts:        BannerOptions{LAN: &LANURLs{Addresses: []lanaddr.Address{wifi, ethernet}, Port: 9870}},
			wantURL:     "http://192.168.1.5:9870",
			wantCaption: "Scan to connect · Local network (Wi-Fi)",
		},
		{
			name: "nothing to scan",
			opts: BannerOptions{LAN: &LANURLs{Port: 9870}},
		},
		{
			name: "no LAN offered",
			opts: BannerOptions{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, caption := scanTarget(tt.opts)
			if url != tt.wantURL || caption != tt.wantCaption {
				t.Errorf("scanTarget() = %q, %q; want %q, %q", url, caption, tt.wantURL, tt.wantCaption)
			}
		})
	}
}

// Dev mode's port serves no app, so it offers no LAN URL at all — not even
// reading the addresses, whose error would then be noise.
func TestReadLANURLs(t *testing.T) {
	wifi := addr("192.168.1.5", "en0", lanaddr.KindLAN)
	read := func() ([]lanaddr.Address, error) { return []lanaddr.Address{wifi}, nil }

	if got := ReadLANURLs(true, func() ([]lanaddr.Address, error) {
		t.Fatal("dev mode read the addresses")
		return nil, nil
	}, 9870); got != nil {
		t.Errorf("dev mode: got %+v, want nil", got)
	}

	got := ReadLANURLs(false, read, 9870)
	if got == nil || got.Port != 9870 || len(got.Addresses) != 1 || got.Addresses[0] != wifi || got.Err != nil {
		t.Errorf("got %+v, want the read addresses on port 9870", got)
	}

	failed := ReadLANURLs(false, func() ([]lanaddr.Address, error) { return nil, errors.New("boom") }, 9870)
	if failed == nil || failed.Err == nil {
		t.Errorf("a failed read must reach the banner, got %+v", failed)
	}
}
