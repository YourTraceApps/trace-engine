// Command phoneclient stands in for the Trace Chat app on a phone in the
// Docker tests. It follows the phone wire format that internal/pool/phonepair.go
// and phoneapi.go serve, and imports nothing from internal/, so it shows
// that the wire format alone is enough to build the app.
//
//	phoneclient pair <url> <phone-name> <file>
//	    Pairs with the computer in the QR code's traceengine://pair URL, or in a
//	    sent link (https://…/join#…). Prints the code to check
//	    ("CODE: ABC-DEF"), waits (up to 2 minutes) for the person to allow it on
//	    the computer (an invite needs no Allow: finish answers at once), then
//	    saves the key and members to <file>. With a business, it also prints
//	    "BUSINESS: <name>, as <person>".
//	phoneclient hello [--member name] <file>
//	    Asks each saved member in turn until one answers; prints who answered.
//	phoneclient ask [--member name] <file> <question>
//	    Like hello, then streams a chat answer from that computer and prints it.
//
// --member limits the attempt to the saved member with that name. Errors print
// as "ERROR <status> <code>: <message>" and the exit code is 1.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type member struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Addr        string `json:"addr"`
}

type saved struct {
	Key     string   `json:"key"`
	PhoneID string   `json:"phone_id"`
	Members []member `json:"members"`
}

// apiError is an error answer from a computer, in the contract's format.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("ERROR %d %s: %s", e.Status, e.Code, e.Message)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: phoneclient pair|hello|ask ...")
	}
	cmd, args := args[0], args[1:]
	only := ""
	if len(args) >= 2 && args[0] == "--member" {
		only, args = args[1], args[2:]
	}
	switch {
	case cmd == "pair" && len(args) == 3:
		return pair(args[0], args[1], args[2])
	case cmd == "hello" && len(args) == 1:
		return withMember(args[0], only, nil)
	case cmd == "ask" && len(args) == 2:
		return ask(args[0], only, args[1])
	}
	return errors.New("usage: phoneclient pair <url> <phone-name> <file> | hello [--member name] <file> | ask [--member name] <file> <question>")
}

// client pins the certificates: the connection is accepted only when the
// SHA-256 of the first certificate is in the set. The chain, the host name
// and the expiry date are ignored.
func client(pins map[string]bool, headerTimeout time.Duration) *http.Client {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // the pin below is the check
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			sum := sha256.Sum256(raw[0])
			if !pins[hex.EncodeToString(sum[:])] {
				return errors.New("certificate does not match the pinned fingerprint")
			}
			return nil
		},
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:       cfg,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: headerTimeout,
		DisableKeepAlives:     true,
	}}
}

// call sends one request. It sends no Origin header. A non-2xx answer in the
// contract's error format comes back as *apiError. The caller closes the body.
func call(c *http.Client, addr, method, path, key string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "https://"+addr+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		var e struct {
			Error struct{ Message, Code string }
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = json.Unmarshal(raw, &e)
		return nil, &apiError{resp.StatusCode, e.Error.Code, e.Error.Message}
	}
	return resp, nil
}

func callJSON(c *http.Client, addr, method, path, key string, body, out any) (int, error) {
	resp, err := call(c, addr, method, path, key, body)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

// pairCode is the code both screens show: the SHA-256 of the contract's label,
// the fingerprint's and secret's raw bytes and both nonces, read as a
// big-endian number, six base-31 digits from the low end, a dash after three.
func pairCode(f, s string, nC, nP []byte) (string, error) {
	fb, err := hex.DecodeString(f)
	if err != nil {
		return "", err
	}
	sb, err := hex.DecodeString(s)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte("trace-phone-pair-v1"))
	h.Write(fb)
	h.Write(sb)
	h.Write(nC)
	h.Write(nP)
	v := new(big.Int).SetBytes(h.Sum(nil))
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	base, mod := big.NewInt(31), new(big.Int)
	var out []byte
	for i := 0; i < 6; i++ {
		v.DivMod(v, base, mod)
		out = append(out, alphabet[mod.Int64()])
		if i == 2 {
			out = append(out, '-')
		}
	}
	return string(out), nil
}

func isHex(s string, n int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == n && s == strings.ToLower(s)
}

// pairQuery is the pairing parameters of a QR code's traceengine://pair URL,
// or of a sent link, https://…/join#<the same query>: everything after # is
// the query (browsers never send it). Parameters it doesn't know (i, b, p,
// and any later ones) are left alone, as Trace Chat does.
func pairQuery(link string) (url.Values, bool) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, false
	}
	switch {
	case u.Scheme == "traceengine" && u.Host == "pair":
		return u.Query(), true
	case u.Scheme == "https" && u.Path == "/join" && u.Fragment != "":
		q, err := url.ParseQuery(u.EscapedFragment())
		return q, err == nil
	}
	return nil, false
}

func pair(link, phoneName, file string) error {
	q, ok := pairQuery(link)
	if !ok {
		return errors.New("that is not a Trace Engine pairing link")
	}
	if q.Get("v") != "1" {
		return errors.New("Update Trace Chat to connect.")
	}
	f, s, name, addrs := q.Get("f"), q.Get("s"), q.Get("n"), q["a"]
	if !isHex(f, 32) || !isHex(s, 16) || len(addrs) == 0 {
		return errors.New("that pairing link is not valid")
	}
	if len(addrs) > 4 {
		addrs = addrs[:4]
	}
	c := client(map[string]bool{f: true}, 15*time.Second)

	nP := make([]byte, 32)
	_, _ = rand.Read(nP)
	commit := sha256.Sum256(append([]byte("trace-phone-commit-v1"), nP...))
	var st struct{ Session, Nonce string }
	addr := ""
	var lastErr error
	for _, a := range addrs { // in order, 3 s to connect to each
		_, err := callJSON(c, a, "POST", "/phone/v1/pair/start", "", map[string]string{
			"secret": s, "phone_name": phoneName, "commit": hex.EncodeToString(commit[:]),
		}, &st)
		if err == nil {
			addr = a
			break
		}
		var ae *apiError
		if errors.As(err, &ae) {
			return err
		}
		lastErr = err
	}
	if addr == "" {
		return fmt.Errorf("could not reach %s: %v", name, lastErr)
	}
	nC, err := hex.DecodeString(st.Nonce)
	if err != nil || len(nC) != 32 {
		return errors.New("bad nonce from the computer")
	}
	if _, err := callJSON(c, addr, "POST", "/phone/v1/pair/reveal", "", map[string]string{
		"session": st.Session, "nonce": hex.EncodeToString(nP),
	}, nil); err != nil {
		return err
	}
	code, err := pairCode(f, s, nC, nP)
	if err != nil {
		return err
	}
	fmt.Printf("CODE: %s\n", code) // "Check that %s shows this code"
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		var fin struct {
			Status  string                    `json:"status"`
			Key     string                    `json:"key"`
			PhoneID string                    `json:"phone_id"`
			Members []member                  `json:"members"`
			Comp    struct{ ID, Name string } `json:"computer"`
			// Business is there only from a computer whose edition has one.
			Business *struct{ Name, Person string } `json:"business"`
		}
		status, err := callJSON(c, addr, "POST", "/phone/v1/pair/finish", "", map[string]string{"session": st.Session}, &fin)
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == 429 && ae.Code == "too_many_tries" {
			err = nil // keep polling until the 2 minutes are up
		}
		if errors.As(err, &ae) {
			return err // 403, 410 and the like are final
		}
		if err != nil { // a network error: try again
			time.Sleep(time.Second)
			continue
		}
		if status == 200 {
			b, _ := json.Marshal(saved{Key: fin.Key, PhoneID: fin.PhoneID, Members: fin.Members})
			if err := os.WriteFile(file, b, 0o600); err != nil {
				return err
			}
			fmt.Printf("PAIRED with %s (%d computers)\n", fin.Comp.Name, len(fin.Members))
			if fin.Business != nil {
				fmt.Printf("BUSINESS: %s, as %s\n", fin.Business.Name, fin.Business.Person)
			}
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("timed out waiting for the computer to allow this phone")
}

func load(file string) (*saved, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var sv saved
	if err := json.Unmarshal(b, &sv); err != nil {
		return nil, err
	}
	return &sv, nil
}

func pins(ms []member) map[string]bool {
	p := map[string]bool{}
	for _, m := range ms {
		p[m.Fingerprint] = true
	}
	return p
}

// fatal marks an error that must not go on to another computer: the answer
// had already started, or the request is wrong.
type fatal struct{ error }

// retryable says whether the contract (item 6) goes on to the next member: a
// connect failure, a timeout before the first byte, 503 waking_up, or 401
// unknown_phone / missing_key (another member may know the key; a rescan is
// for when every member says so). 401 phone_removed is final, and so is any
// other error.
func retryable(err error) bool {
	var f fatal
	if errors.As(err, &f) {
		return false
	}
	var ae *apiError
	if errors.As(err, &ae) {
		return (ae.Status == 503 && ae.Code == "waking_up") ||
			(ae.Status == 401 && (ae.Code == "unknown_phone" || ae.Code == "missing_key"))
	}
	return true
}

type conn struct {
	c    *http.Client
	addr string
	key  string
}

// withMember says hello to each saved member in turn (only the one named by
// only, if set). Once one answers, its fresh member list replaces the saved
// one (unless empty), the client is pinned to that list, and use runs against
// that computer; if use fails in a retryable way (models or the start of the
// chat), the next member is tried. use may be nil (hello only).
func withMember(file, only string, use func(*conn) error) error {
	sv, err := load(file)
	if err != nil {
		return err
	}
	var last error = errors.New("no saved computers")
	for _, m := range append([]member(nil), sv.Members...) {
		if only != "" && m.Name != only {
			continue
		}
		var h struct {
			Computer struct{ ID, Name string } `json:"computer"`
			Phone    struct{ ID, Name string } `json:"phone"`
			Version  string                    `json:"version"`
			Members  []member                  `json:"members"`
		}
		if _, err := callJSON(client(pins(sv.Members), 10*time.Second), m.Addr, "GET", "/phone/v1/hello", sv.Key, nil, &h); err != nil {
			if !retryable(err) {
				return err
			}
			fmt.Printf("%s: %v\n", m.Name, err)
			last = err
			continue
		}
		if len(h.Members) > 0 { // an empty list never wipes the saved one
			sv.Members = h.Members
			b, _ := json.Marshal(sv)
			_ = os.WriteFile(file, b, 0o600)
		}
		fmt.Printf("HELLO from %s (%s), phone %s, %d computers\n", h.Computer.Name, h.Version, h.Phone.Name, len(h.Members))
		if use == nil {
			return nil
		}
		// Pinned to the latest list; a generous wait for a slow first byte.
		if err := use(&conn{c: client(pins(sv.Members), 120*time.Second), addr: m.Addr, key: sv.Key}); err != nil {
			if !retryable(err) {
				return err
			}
			fmt.Printf("%s: %v\n", m.Name, err)
			last = err
			continue
		}
		return nil
	}
	return last
}

func ask(file, only, question string) error {
	return withMember(file, only, func(cn *conn) error { return chat(cn, question) })
}

func chat(cn *conn, question string) error {
	var models struct {
		Data []struct{ ID string } `json:"data"`
	}
	if _, err := callJSON(cn.c, cn.addr, "GET", "/phone/v1/models", cn.key, nil, &models); err != nil {
		return err
	}
	if len(models.Data) > 0 {
		fmt.Printf("MODEL %s\n", models.Data[0].ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, _ := json.Marshal(map[string]any{
		"model": "default", "stream": true,
		"messages": []map[string]string{{"role": "user", "content": question}},
	})
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://"+cn.addr+"/phone/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cn.key)
	resp, err := cn.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct{ Message, Code string }
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = json.Unmarshal(raw, &e)
		return &apiError{resp.StatusCode, e.Error.Code, e.Error.Message}
	}
	var text strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	done := false
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			done = true
			break
		}
		var ev struct {
			Error   *struct{ Message string } `json:"error"`
			Choices []struct {
				Delta struct{ Content string } `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		if ev.Error != nil {
			fmt.Printf("STREAM ERROR: %s\n", ev.Error.Message)
			return fatal{errors.New("the answer stopped: " + ev.Error.Message)}
		}
		for _, ch := range ev.Choices {
			text.WriteString(ch.Delta.Content)
		}
	}
	if !done {
		return fatal{errors.New("the answer ended without [DONE]")}
	}
	fmt.Printf("ANSWER: %s\n", strings.TrimSpace(text.String()))
	return nil
}
