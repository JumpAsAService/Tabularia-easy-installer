package install

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
)

// Tabularia answers on this computer only, and the ports of its node are settled when it is
// made. The colleagues come in through a container of their own, next to the node: it is
// turned on and off at any time, and there is nothing in it to lose.

const (
	StepShare   = "share"
	StepUnshare = "unshare"
	sharePort   = 8081                       // of this computer: this one or one of the next, and from then on always that
	shareLabel  = "tabularia-installer.node" // on the container: the node it leads to
)

func shareName(cluster string) string { return cluster + "-network" }

// Shared is how the colleagues come in.
type Shared struct {
	Port  int       `json:"port"`
	URL   string    `json:"url,omitempty"`   // empty: this computer is in no network of theirs
	IP    string    `json:"ip,omitempty"`    // of this computer in that network
	HTTPS string    `json:"https,omitempty"` // MadeOwn or Company; empty: in clear
	Name  string    `json:"name,omitempty"`  // the one in the company's certificate
	Lost  bool      `json:"lost,omitempty"`  // in the network that name does not lead here
	Until time.Time `json:"until,omitzero"`  // when the certificate ends
	Wrong []string  `json:"wrong,omitempty"` // what keeps them out, or is about to: the names of the sentences
	Tell  []string  `json:"tell"`            // and what whoever lets them in has to know
}

// shared says whether they can now. What Docker says counts, not what was asked for.
func shared(ctx context.Context, name string) *Shared {
	c, err := inspect(ctx, shareName(name))
	if err != nil || !c.shares() || !c.State.Running {
		return nil
	}
	s := &Shared{Port: c.port("8080"), IP: lan()}
	scheme, host := "http", s.IP
	if l := strings.Fields(c.Config.Labels[httpsLabel]); len(l) > 1 {
		scheme, s.HTTPS = "https", MadeOwn
		s.Until, _ = time.Parse(time.RFC3339, l[1])
		if len(l) > 2 {
			host, s.HTTPS, s.Name = l[2], Company, l[2]
			s.Lost = !leads(ctx, s.Name)
		}
	}
	if host != "" {
		s.URL = fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, strconv.Itoa(s.Port)))
	}
	s.say()
	return s
}

// opens is the address of the colleagues, when it takes somewhere.
func (s *Shared) opens() string {
	if s == nil || s.Lost {
		return ""
	}
	return s.URL
}

// say chooses the sentences.
func (s *Shared) say() {
	if s.Lost {
		s.Wrong = append(s.Wrong, "ui.share_astray")
	}
	ends := s.HTTPS != "" && time.Until(s.Until) < 14*24*time.Hour
	s.Tell = []string{"ui.share_awake"}
	switch s.HTTPS {
	case Company:
		if ends {
			s.Wrong = append(s.Wrong, "ui.share_ends")
		}
		s.Tell = append(s.Tell, "ui.share_company")
		if s.IP != "" {
			s.Tell = append(s.Tell, "ui.share_name")
		}
	case MadeOwn:
		if ends {
			s.Wrong = append(s.Wrong, "ui.share_ends_own")
		}
		s.Tell = append(s.Tell, "ui.share_moves", "ui.share_own")
	default:
		s.Tell = append(s.Tell, "ui.share_moves", "ui.share_plain")
	}
	s.Tell = append(s.Tell, "ui.share_try")
}

// Address is where Tabularia is to be opened. When the colleagues can come in it is theirs,
// for everybody: the links one makes in Tabularia begin with the address one is at.
func Address(ctx context.Context, name string, st *State) string {
	return cmp.Or(shared(ctx, name).opens(), URL(st.Port))
}

// lan is the address of this computer on the way out to the others: there are many, and the
// rest are of Docker or of nobody. Nothing is sent to know it. A public one is not given:
// nobody is let in from there.
var lan = func() string {
	c, err := net.Dial("udp4", "192.0.2.1:9") // nobody's, by the rules of the internet
	if err != nil {
		return ""
	}
	defer c.Close()
	if ip := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap(); letsIn(ip) {
		return ip.String()
	}
	return ""
}

// letsIn: whoever is at an address like this is let in (assets/network.caddy).
func letsIn(ip netip.Addr) bool {
	return ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

// shares: the container was made here. No other is touched.
func (c *container) shares() bool { return c != nil && c.Config.Labels[shareLabel] != "" }

// ShareSteps lets the colleagues in. Done again it changes nothing, or puts right what is
// not as it should be. How is what is asked for the connection; nil: as it was.
func ShareSteps(name string, h Home, how *HTTPS) []engine.Step {
	return []engine.Step{
		// the door must believe what the container says of who comes in: one made by an older
		// installer does not
		{ID: StepDoor, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			st, node, err := ours(ctx, name, h)
			switch {
			case err != nil:
				return engine.Msg{}, err
			case st.gone(node):
				return engine.Msg{}, engine.Fail("cluster_gone", nil)
			case node == nil || st.Making != 0:
				return engine.Msg{}, engine.Fail("not_finished", nil)
			case !node.State.Running:
				return engine.Msg{}, engine.Fail("share_asleep", nil)
			case st.against() != 0: // with another version goes another door
				return engine.M("done.service", "what", URL(st.Port)), nil
			}
			return service(h, StepDoor, "door", URL(st.Port), nil).Do(ctx, r)
		}},
		{ID: StepShare, Needs: []string{StepDoor}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			https, err := h.settleHTTPS(how)
			if err != nil {
				return engine.Msg{}, err
			}
			port, err := share(ctx, name, h, https, r)
			if err != nil {
				return engine.Msg{}, err
			}
			r.Note(engine.M("note.answering"))
			at, client := URL(port), http.DefaultClient
			if https.on() {
				at = "https" + strings.TrimPrefix(at, "http")
				if client, err = https.client(); err != nil {
					return engine.Msg{}, engine.Fail("unexpected", err)
				}
			}
			if err := answersAt(ctx, client, at, time.Minute); err != nil {
				return engine.Msg{}, engine.Fail("no_answer", err, "url", at)
			}
			return engine.M("done.share", "port", port), nil
		}},
	}
}

// reshareStep gives the colleagues the way in of the new version, if they could come in: it may
// have another image, or other words. Without it Tabularia is upgraded all the same, and
// somebody has to know that they are out.
func reshareStep(o Options, h Home) engine.Step {
	return engine.Step{ID: StepShare, Needs: []string{StepOpen}, Optional: true, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		if shared(ctx, o.Name) == nil {
			return engine.M("done.unshare"), nil
		}
		https, err := h.settleHTTPS(nil)
		port := 0
		if err == nil {
			port, err = share(ctx, o.Name, h, https, r)
		}
		if err != nil {
			old := shared(ctx, o.Name)
			if old == nil {
				return engine.Msg{}, engine.Fail("share_closed", err)
			}
			r.Log(err.Error()) // the one of before goes on working
			port = old.Port
		}
		return engine.M("done.share", "port", port), nil
	}}
}

// UnshareSteps keeps them out again. The port stays theirs, for the next time.
func UnshareSteps(name string, h Home) []engine.Step {
	return []engine.Step{{ID: StepUnshare, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		if _, _, err := ours(ctx, name, h); err != nil {
			return engine.Msg{}, err
		}
		if err := unshare(ctx, name); err != nil {
			return engine.Msg{}, err
		}
		return engine.M("done.unshare"), nil
	}}}
}

func unshare(ctx context.Context, name string) error {
	c, err := inspect(ctx, shareName(name))
	if err != nil {
		return trouble(ctx, err)
	}
	if !c.shares() {
		return nil
	}
	if _, err := docker(ctx, "rm", "--force", "--volumes", c.ID); err != nil { // the certificate goes with it
		return engine.Fail("unexpected", err)
	}
	return nil
}

// share has the container there, as it should be, and gives its port.
func share(ctx context.Context, name string, h Home, https *HTTPS, r *engine.Reporter) (int, error) {
	st, node, err := ours(ctx, name, h)
	if err != nil {
		return 0, err
	}
	if node == nil {
		return 0, engine.Fail("cluster_gone", nil)
	}
	is, err := inspect(ctx, shareName(name))
	if err != nil {
		return 0, trouble(ctx, err)
	}
	if is != nil && !is.shares() {
		return 0, engine.Fail("share_taken", nil, "name", shareName(name))
	}
	if https == nil && is != nil && is.Config.Labels[httpsLabel] != "" { // its file went away: never in clear by itself
		return 0, engine.Fail("https_lost", nil)
	}
	image, config := shareImage(), shareConfig(name, st.Lang, https.on())
	port := st.Network
	if is != nil {
		if port == 0 { // of an installation that lost its files
			port = is.port("8080")
		}
		if is.State.Running && is.Config.Image == image && is.Config.Labels[shareLabel] == node.ID && is.Config.Labels[httpsLabel] == https.label() && slices.Contains(is.Config.Env, "CADDYFILE="+config) {
			return port, nil
		}
	}
	// before anything is taken away: without the image the old one goes on working
	r.Note(engine.M("note.service"))
	theirs := onHost(ctx, image)
	if err := fetch(ctx, image, r); err != nil {
		return 0, err
	}
	if !theirs { // uninstalling takes it away again
		st.Image = image
		if err := h.write("state.json", st); err != nil {
			return 0, engine.Fail("cannot_write", err, "dir", string(h))
		}
	}
	if err := unshare(ctx, name); err != nil {
		return 0, err
	}
	networks := slices.Sorted(maps.Keys(node.NetworkSettings.Networks))
	if len(networks) == 0 {
		return 0, engine.Fail("cluster_failed", fmt.Errorf("%s is in no network", h.Node()))
	}
	run := func(port int) error {
		args := []string{"--name", shareName(name), "--label", shareLabel + "=" + node.ID, "--label", httpsLabel + "=" + https.label(),
			"--network", networks[0], "--publish", fmt.Sprintf("0.0.0.0:%d:8080", port), "--restart", "unless-stopped",
			// it reads and passes on: for that it can be nobody, and write nothing
			"--user", "65534:65534", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only", "--tmpfs", "/tmp",
			"--memory", "128m", "--log-driver", "local",
			// not a file of this computer: some Dockers see only a few of its folders
			"--env", "CADDYFILE=" + config, image, "sh", "-c", `printf %s "$CADDYFILE" >/tmp/Caddyfile && exec caddy run --config /tmp/Caddyfile --adapter caddyfile`}
		var err error
		if !https.on() {
			_, err = docker(ctx, append([]string{"run", "--detach"}, args...)...)
		} else if _, err = docker(ctx, append([]string{"create", "--volume", "/tls"}, args...)...); err == nil {
			// not in the settings as the rest: whoever asks Docker about the container sees them
			var b []byte
			if b, err = https.packed(); err == nil {
				_, err = dockerGiven(ctx, bytes.NewReader(b), "cp", "-", shareName(name)+":/tls")
			}
			if err == nil {
				_, err = docker(ctx, "start", shareName(name))
			}
		}
		if err != nil {
			unshare(context.WithoutCancel(ctx), name) // Docker leaves there what it could not start
		}
		return err
	}
	given := port
	for port = cmp.Or(given, freeFrom(sharePort)); ; port = freeFrom(port + 1) {
		err := run(port)
		if err == nil {
			break
		}
		taken := kindProblem(err, port).Code == "port_taken"
		switch {
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case taken && given != 0: // the colleagues have it already: no other will do
			return 0, engine.Fail("share_port", err, "port", port)
		case !taken || port > sharePort+100:
			return 0, engine.Fail("unexpected", err)
		}
	}
	if st.Network != port {
		st.Network = port
		if err := h.write("state.json", st); err != nil {
			return 0, engine.Fail("cannot_write", err, "dir", string(h))
		}
	}
	return port, nil
}

// shareImage is the program that is the door too: one version to follow.
func shareImage() string {
	b, _ := assets.ReadFile("assets/door.yaml")
	return imagesOf(string(b))[0]
}

// shareConfig is what the container does, with its two pages in the person's language.
func shareConfig(name, lang string, https bool) string {
	b, _ := assets.ReadFile("assets/network.caddy")
	w := i18n.Load(lang)
	if https {
		b = bytes.ReplaceAll(b, []byte("#https "), nil)
	}
	return strings.NewReplacer("NODE", nodeName(name)+":"+strconv.Itoa(doorPort), "LANGUAGE", w.Lang,
		"OUTSIDE", w.T("ui.page_outside"), "ASLEEP", w.T("ui.page_asleep")).Replace(string(b))
}
