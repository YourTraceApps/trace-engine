package pool

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"time"

	"aigate/internal/store"
)

// jobReadTimeout bounds reading a job piece's program and input. It takes
// the place of the listener's shorter limit, once the sender is known to
// be a member.
const jobReadTimeout = 5 * time.Minute

// SetJobs sets the handler that runs one piece of a job for another member.
// It is only reached through the member-checked /pool/v1/job route, and
// decides for itself whether this computer takes jobs. The handler lifts
// the read deadline once it has the body (http.ResponseController).
func (n *Node) SetJobs(h http.Handler) {
	n.mu.Lock()
	n.jobs = h
	n.mu.Unlock()
}

// serveJob answers POST /pool/v1/job for a member, after the checks
// /pool/v1/chat makes: the member, an extension's say, this computer's
// rules. All before the body is read.
func (n *Node) serveJob(w http.ResponseWriter, r *http.Request, peer []byte) {
	m, ok, err := n.st.MemberByFingerprint(Fingerprint(peer))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if !ok {
		writeError(w, "not_a_member")
		return
	}
	if n.refuseMember(w, m.ID, true) {
		return
	}
	n.mu.Lock()
	jobs, accept := n.jobs, n.accept
	n.mu.Unlock()
	if jobs == nil || n.ext.Paused() || (accept != nil && !accept()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not_sharing"})
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(jobReadTimeout))
	out := r.Clone(r.Context())
	out.Header = http.Header{} // nothing the caller says of itself is passed on
	jobs.ServeHTTP(w, out)
}

// SendJob gives a piece of a job to member m and returns its answer as it
// starts, over the same pinned connection as a question. There is no limit
// on how long the piece runs: the caller ends ctx when it is no longer
// wanted or the member has gone. The caller closes the body.
func (n *Node) SendJob(ctx context.Context, m store.Member, body []byte) (*http.Response, error) {
	tr := n.forwardTransport(m.Fingerprint)
	tr.ResponseHeaderTimeout = 0
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	u := url.URL{Scheme: "https", Host: m.Addr, Path: "/pool/v1/job"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	return client.Do(req)
}
