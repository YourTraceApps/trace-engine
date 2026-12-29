package adminclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// PoolState is this computer, the computers working with it, and the window
// for being added.
type PoolState struct {
	Self struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		// Hardware is what the computer brings, in words.
		Hardware string  `json:"hardware"`
		MemoryGB float64 `json:"memory_gb"`
		Cores    int     `json:"cores"`
	} `json:"self"`
	Members []PoolMember `json:"members"`
	Join    PoolJoin     `json:"join"`
	// Phones are the phones and laptops added with Trace Chat, and
	// PhonePairing the window for adding one.
	Phones       []PoolPhone      `json:"phones"`
	PhonePairing PoolPhonePairing `json:"phone_pairing"`
	// LastAnswer is nil until something has been answered. By is the
	// computer's name, or "This computer" for this one.
	LastAnswer *PoolAnswer `json:"last_answer"`
	// Fallback is nil unless another model stands in for the one chosen.
	Fallback *PoolFallback `json:"fallback"`
	// Rules are this computer's own sharing rules, and SharingNow what they
	// make of this moment.
	Rules      PoolRules  `json:"rules"`
	SharingNow SharingNow `json:"sharing_now"`
	// Laptop is true when this computer has a battery. IdleKnown is false
	// when the system cannot say whether someone is using it.
	Laptop    bool `json:"laptop"`
	IdleKnown bool `json:"idle_known"`
	// Jobs is whether this computer runs jobs for the others.
	Jobs bool `json:"jobs"`
	// Findable is whether other computers on the network can find this one
	// while its app is open.
	Findable bool `json:"findable"`
	// More is whatever else the gateway said about the pool: fields an
	// edition built on it added, passed on to the page as they came.
	More map[string]json.RawMessage `json:"-"`
}

// UnmarshalJSON keeps the fields PoolState has no name for in More.
func (p *PoolState) UnmarshalJSON(data []byte) error {
	type plain PoolState
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	for _, known := range poolStateFields {
		delete(all, known)
	}
	*p = PoolState(v)
	if len(all) > 0 {
		p.More = all
	}
	return nil
}

// MarshalJSON writes More's fields beside PoolState's own, which win.
func (p PoolState) MarshalJSON() ([]byte, error) {
	type plain PoolState
	own, err := json.Marshal(plain(p))
	if err != nil || len(p.More) == 0 {
		return own, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(own, &all); err != nil {
		return nil, err
	}
	for k, v := range p.More {
		if _, taken := all[k]; !taken {
			all[k] = v
		}
	}
	return json.Marshal(all)
}

// poolStateFields are the JSON names of PoolState's own fields.
var poolStateFields = []string{"self", "members", "join", "phones", "phone_pairing", "last_answer", "fallback",
	"rules", "sharing_now", "laptop", "idle_known", "jobs"}

// PoolRules are what this computer shares. PausedUntil is nil unless
// sharing is paused.
type PoolRules struct {
	Share        bool       `json:"share"`
	OnlyIdle     bool       `json:"only_idle"`
	NotOnBattery bool       `json:"not_on_battery"`
	MaxMemoryPct int        `json:"max_memory_pct"`
	PausedUntil  *time.Time `json:"paused_until"`
	StayAwake    bool       `json:"stay_awake"`
	Combine      bool       `json:"combine"`
	AutoWake     bool       `json:"auto_wake"`
}

// SharingNow says whether this computer is taking work for the others and,
// if not, why: "off", "paused", "in_use" or "on_battery".
type SharingNow struct {
	OK  bool   `json:"ok"`
	Why string `json:"why"`
}

// Paused reports whether sharing is paused.
func (p PoolState) Paused() bool { return !p.SharingNow.OK && p.SharingNow.Why == "paused" }

// RulesChange is any of the rules to change; nil fields are left as they are.
type RulesChange struct {
	Share        *bool `json:"share,omitempty"`
	OnlyIdle     *bool `json:"only_idle,omitempty"`
	NotOnBattery *bool `json:"not_on_battery,omitempty"`
	MaxMemoryPct *int  `json:"max_memory_pct,omitempty"`
	StayAwake    *bool `json:"stay_awake,omitempty"`
	Combine      *bool `json:"combine,omitempty"`
	AutoWake     *bool `json:"auto_wake,omitempty"`
}

// PoolAnswer is which computer answered last, and when.
type PoolAnswer struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// PoolFallback says Using answers while the model chosen, Asked, is away.
type PoolFallback struct {
	Asked string `json:"asked"`
	Using string `json:"using"`
	// Why is "combine" when Asked needs more of the person's computers
	// than are helping now; empty when it is away.
	Why string `json:"why,omitempty"`
}

// PoolStatus is what a computer last said about itself.
type PoolStatus struct {
	Away     bool     `json:"away"`
	Busy     int      `json:"busy"`
	Models   []string `json:"models"`
	MemoryGB float64  `json:"memory_gb"`
	Cores    int      `json:"cores"`
	GPU      bool     `json:"gpu"`
	Hardware string   `json:"hardware"`
	System   string   `json:"system"` // such as linux/amd64
	// Sharing and Why: whether the computer's own rules let it take work
	// now, and the reason code when not.
	Sharing bool   `json:"sharing"`
	Why     string `json:"why"`
	// Fetching is set while the computer downloads the model in use.
	Fetching *PoolFetching `json:"fetching"`
}

// PoolFetching is a background download on another computer.
type PoolFetching struct {
	Model   string  `json:"model"`
	Percent float64 `json:"percent"`
}

// MarshalJSON writes no models as [] rather than null.
func (s PoolStatus) MarshalJSON() ([]byte, error) {
	type plain PoolStatus
	if s.Models == nil {
		s.Models = []string{}
	}
	return json.Marshal(plain(s))
}

// PoolMember is a computer working with this one.
type PoolMember struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Addr    string    `json:"addr"`
	AddedAt time.Time `json:"added_at"`
	// Status is nil until the computer has said how it is.
	Status *PoolStatus `json:"status"`
}

// PoolJoin is the state of waiting to be added by another computer.
type PoolJoin struct {
	Open      bool       `json:"open"`
	Code      string     `json:"code"`
	FromName  string     `json:"from_name"`
	Joined    bool       `json:"joined"`
	Confirmed bool       `json:"confirmed"`
	Until     *time.Time `json:"until"`
	// Expected is true while the wait is for one computer that is
	// confirmed without a code; Error is a code for such a wait that
	// ended unjoined.
	Expected bool `json:"expected"`
	// Asked is true when another computer opened it by asking to connect.
	Asked bool   `json:"asked"`
	Error string `json:"error"`
}

// PoolPhone is a phone or laptop that can ask the group. AddedBy is the
// computer that allowed it.
type PoolPhone struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	AddedBy string    `json:"added_by"`
	AddedAt time.Time `json:"added_at"`
}

// PoolPhonePairing is the window for adding a phone. URL is what the QR code
// holds and is never shown as text. Once a phone has started, PhoneName and
// Code are set; Allowed is true once this computer's person said the codes
// match; PhoneID is set once the phone has its key.
type PoolPhonePairing struct {
	Open      bool       `json:"open"`
	URL       string     `json:"url"`
	Until     *time.Time `json:"until"`
	PhoneName string     `json:"phone_name"`
	Code      string     `json:"code"`
	Allowed   bool       `json:"allowed"`
	PhoneID   string     `json:"phone_id"`
}

// NearbyComputer is a computer waiting to be added.
type NearbyComputer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *Client) Pool(ctx context.Context) (PoolState, error) {
	var p PoolState
	err := c.call(ctx, http.MethodGet, "/admin/pool", nil, &p)
	return p, err
}

// OpenJoin starts waiting to be added by another computer.
func (c *Client) OpenJoin(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/pool/join", map[string]any{}, nil)
}

// CloseJoin stops waiting.
func (c *Client) CloseJoin(ctx context.Context) error {
	return c.call(ctx, http.MethodDelete, "/admin/pool/join", nil, nil)
}

// ConfirmJoin says the code shown here matches the other computer's.
func (c *Client) ConfirmJoin(ctx context.Context, code string) error {
	return c.call(ctx, http.MethodPost, "/admin/pool/join/confirm", map[string]string{"code": code}, nil)
}

// RejectJoin says the codes don't match; the wait carries on.
func (c *Client) RejectJoin(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/pool/join/reject", map[string]any{}, nil)
}

// Nearby lists computers waiting to be added.
func (c *Client) Nearby(ctx context.Context) ([]NearbyComputer, error) {
	var n []NearbyComputer
	err := c.call(ctx, http.MethodGet, "/admin/pool/nearby", nil, &n)
	return n, err
}

// HelloTimeout bounds Hello: the gateway looks for the computer for up to
// 2 s, gives its hello 10 s to answer, then gives the reveal 10 s more
// (22 s in all). A variable so tests can shorten it.
var HelloTimeout = 25 * time.Second

// ErrUnreachable means the other computer took too long to answer. Its text
// is shown to the person as it is.
var ErrUnreachable = errors.New("Couldn't reach that computer. Try again.")

// Hello asks a waiting computer to show a code, and returns that code. It
// gives up after HelloTimeout with ErrUnreachable.
func (c *Client) Hello(ctx context.Context, id string) (string, error) {
	hctx, cancel := context.WithTimeout(ctx, HelloTimeout)
	defer cancel()
	req, err := c.request(hctx, http.MethodPost, "/admin/pool/hello/"+url.PathEscape(id), map[string]any{})
	if err != nil {
		return "", err
	}
	resp, err := (&http.Client{}).Do(req) // hctx is the timeout
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
			return "", ErrUnreachable
		case errors.Is(err, context.Canceled):
			return "", context.Canceled
		}
		return "", ErrNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", readError(resp)
	}
	var v struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return "", err
	}
	return v.Code, nil
}

// ApprovePool adds the computer that said hello. It returns once the other
// computer has confirmed, which can take a couple of minutes, so it has no
// timeout of its own: ctx decides.
func (c *Client) ApprovePool(ctx context.Context, id string) error {
	req, err := c.request(ctx, http.MethodPost, "/admin/pool/approve/"+url.PathEscape(id), map[string]any{})
	if err != nil {
		return err
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return ErrNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	return nil
}

// WakeComputer wakes one that is asleep.
func (c *Client) WakeComputer(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/admin/pool/members/"+url.PathEscape(id)+"/wake", nil, nil)
}

// RemoveComputer takes a computer out of the group.
func (c *Client) RemoveComputer(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/admin/pool/members/"+url.PathEscape(id), nil, nil)
}

// SetRules changes this computer's sharing rules.
func (c *Client) SetRules(ctx context.Context, ch RulesChange) error {
	return c.call(ctx, http.MethodPut, "/admin/pool/rules", ch, nil)
}

// Around is the computers on the network that can be connected, and the
// others seen there.
type Around struct {
	Computers []NearbyComputer `json:"computers"`
	Others    []NearbyComputer `json:"others"`
}

func (c *Client) Around(ctx context.Context) (Around, error) {
	var a Around
	err := c.call(ctx, http.MethodGet, "/admin/pool/around", nil, &a)
	return a, err
}

// SetFindable says whether other computers can find this one.
func (c *Client) SetFindable(ctx context.Context, on bool) error {
	return c.call(ctx, http.MethodPut, "/admin/pool/findable", map[string]bool{"on": on}, nil)
}

// ScreenPool is Pool from an app that can show another computer's request
// to connect: asking this way keeps this computer findable.
func (c *Client) ScreenPool(ctx context.Context) (PoolState, error) {
	var p PoolState
	err := c.call(ctx, http.MethodGet, "/admin/pool?screen=1", nil, &p)
	return p, err
}

// Job is one job given to this computer.
type Job struct {
	ID          string     `json:"id"`
	Owner       string     `json:"owner,omitempty"` // the app that gave it
	App         string     `json:"app,omitempty"`   // its name, in the history
	Name        string     `json:"name"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Pieces      int        `json:"pieces"`
	Done        int        `json:"done"`
	Failed      int        `json:"failed"`
	Running     int        `json:"running"`
	SecondsLeft *int       `json:"seconds_left,omitempty"`
	Computers   []string   `json:"computers,omitempty"`
	Where       []JobPlace `json:"where,omitempty"`
}

// JobPlace is one computer's part in a job; ID is "" for this computer.
type JobPlace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Running int    `json:"running"`
	Done    int    `json:"done"`
}

// Jobs lists the jobs given to this computer, newest first.
func (c *Client) Jobs(ctx context.Context) ([]Job, error) {
	var out []Job
	err := c.call(ctx, http.MethodGet, "/admin/v1/jobs", nil, &out)
	return out, err
}

// Activity is the history for one stretch of time: "today", "week",
// "month" or "all".
type Activity struct {
	Range   string        `json:"range"`
	Apps    []string      `json:"apps"`
	Answers []AppActivity `json:"answers"`
	Jobs    []Job         `json:"jobs"`
	Bars    []ActivityBar `json:"bars"`
	// Total counts the answers and JobCount the jobs.
	Total    int `json:"total"`
	JobCount int `json:"job_count"`
}

// AppActivity is the answers an app got, by computer.
type AppActivity struct {
	App   string     `json:"app"`
	At    time.Time  `json:"at"`
	Where []JobPlace `json:"where"`
}

// ActivityBar is an hour, a day or a month.
type ActivityBar struct {
	At      time.Time `json:"at"`
	Answers int       `json:"answers"`
	Jobs    int       `json:"jobs"`
}

// Activity looks back over a stretch, for one app or ("") all of them.
func (c *Client) Activity(ctx context.Context, stretch, app string) (Activity, error) {
	var out Activity
	err := c.call(ctx, http.MethodGet, "/admin/activity?"+url.Values{"range": {stretch}, "app": {app}}.Encode(), nil, &out)
	return out, err
}

// ClearActivity forgets the history.
func (c *Client) ClearActivity(ctx context.Context) error {
	return c.call(ctx, http.MethodDelete, "/admin/activity", nil, nil)
}

// Request is a question an app asked lately. Hidden is set for a phone's,
// whose words are not shown.
type Request struct {
	ID       int       `json:"id"`
	App      string    `json:"app"`
	At       time.Time `json:"at"`
	Model    string    `json:"model"`
	Question string    `json:"question"`
	By       string    `json:"by"`
	Times    int       `json:"times"`
	Hidden   bool      `json:"hidden,omitempty"`
}

// Requests lists what apps asked lately, newest first.
func (c *Client) Requests(ctx context.Context) ([]Request, error) {
	var out []Request
	err := c.call(ctx, http.MethodGet, "/admin/requests", nil, &out)
	return out, err
}

// StopJob stops a job.
func (c *Client) StopJob(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/admin/v1/jobs/"+url.PathEscape(id), nil, nil)
}

// SetJobs says whether this computer runs jobs for the others.
func (c *Client) SetJobs(ctx context.Context, on bool) error {
	return c.call(ctx, http.MethodPut, "/admin/pool/jobs", map[string]bool{"on": on}, nil)
}

// Windows reports whether the person's other computers may use this one's
// apps.
func (c *Client) Windows(ctx context.Context) (bool, error) {
	var out struct {
		On bool `json:"on"`
	}
	err := c.call(ctx, http.MethodGet, "/admin/pool/windows", nil, &out)
	return out.On, err
}

// SetWindows says whether the person's other computers may use this one's
// apps.
func (c *Client) SetWindows(ctx context.Context, on bool) error {
	return c.call(ctx, http.MethodPut, "/admin/pool/windows", map[string]bool{"on": on}, nil)
}

// SetStorage says whether the person's other computers may keep files on
// this one, in folder, or the usual one if it is "".
func (c *Client) SetStorage(ctx context.Context, on bool, folder string) error {
	return c.call(ctx, http.MethodPut, "/admin/pool/storage", map[string]any{"on": on, "folder": folder}, nil)
}

// Storage is where this computer keeps files for the others.
type Storage struct {
	On     bool    `json:"on"`
	Folder string  `json:"folder"`
	FreeGB float64 `json:"free_gb"`
}

func (c *Client) Storage(ctx context.Context) (Storage, error) {
	var v Storage
	return v, c.call(ctx, http.MethodGet, "/admin/pool/storage", nil, &v)
}

// Drive is another computer's folder, as this one opens it.
type Drive struct {
	URL      string `json:"url"`
	User     string `json:"user"`
	Password string `json:"password"`
}

func (c *Client) Drive(ctx context.Context, id string) (Drive, error) {
	var v Drive
	return v, c.call(ctx, http.MethodGet, "/admin/pool/members/"+url.PathEscape(id)+"/storage", nil, &v)
}

// SetAppJobs says whether a connected app may run jobs.
func (c *Client) SetAppJobs(ctx context.Context, id string, allowed bool) error {
	return c.call(ctx, http.MethodPost, "/admin/apps/"+url.PathEscape(id)+"/jobs", map[string]bool{"allowed": allowed}, nil)
}

// PauseSharing stops this computer taking work for an hour.
func (c *Client) PauseSharing(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/pool/pause", map[string]any{}, nil)
}

// ResumeSharing ends a pause.
func (c *Client) ResumeSharing(ctx context.Context) error {
	return c.call(ctx, http.MethodDelete, "/admin/pool/pause", nil, nil)
}

// OpenPhonePairing opens the window for adding a phone and returns the link
// the QR code holds.
func (c *Client) OpenPhonePairing(ctx context.Context) (string, error) {
	var v struct {
		URL string `json:"url"`
	}
	err := c.call(ctx, http.MethodPost, "/admin/phones/pair", map[string]any{}, &v)
	return v.URL, err
}

// ClosePhonePairing closes the window and forgets a phone that was pairing.
func (c *Client) ClosePhonePairing(ctx context.Context) error {
	return c.call(ctx, http.MethodDelete, "/admin/phones/pair", nil, nil)
}

// AllowPhone says the code shown here is the one on the phone.
func (c *Client) AllowPhone(ctx context.Context, code string) error {
	return c.call(ctx, http.MethodPost, "/admin/phones/pair/allow", map[string]string{"code": code}, nil)
}

// RejectPhone says the codes don't match.
func (c *Client) RejectPhone(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/phones/pair/reject", map[string]any{}, nil)
}

// RemovePhone takes a phone out of the group.
func (c *Client) RemovePhone(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/admin/phones/"+url.PathEscape(id), nil, nil)
}

// ModelWhere is where a model would run: Where is "here", "member",
// "together" or "none". WordsPerSecond is 0 for "none".
type ModelWhere struct {
	Name           string `json:"name"`
	Where          string `json:"where"`
	Member         string `json:"member"`
	WordsPerSecond int    `json:"words_per_second"`
	Beta           bool   `json:"beta"`
}

// Where asks where each of the models would run and how fast it would
// answer.
func (c *Client) Where(ctx context.Context, names []string) ([]ModelWhere, error) {
	var out []ModelWhere
	q := url.Values{"models": {strings.Join(names, ",")}}
	return out, c.call(ctx, http.MethodGet, "/admin/pool/where?"+q.Encode(), nil, &out)
}
