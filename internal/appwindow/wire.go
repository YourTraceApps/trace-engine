// Package appwindow lets a person use an app that runs on another of their
// computers: pictures of its window one way, the pointer and keys the other.
// The Mac app has the same protocol in Swift (app/Sources/TraceEngineWindows).
package appwindow

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"time"
)

// Each thing sent is its length (4 bytes, big endian, counting the kind),
// its kind (1 byte) and its bytes.
const (
	kindMessage = 0
	kindPicture = 1
	kindSound   = 2
	largest     = 32 << 20
)

// Codecs a picture can be in.
const (
	HEVC = 0
	H264 = 1
)

// App is an app on the computer that runs it.
type App struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon []byte `json:"icon,omitempty"`
	Web  bool   `json:"web,omitempty"` // it opens web pages
}

// Shown is an app to show here: its ID and name on the computer it runs on,
// and that computer's name.
type Shown struct {
	App, Name, From string
	// Pages are web pages to open in it. "" only brings the window forward.
	Pages <-chan string
	// Opened is called once its window has come.
	Opened func()
}

// StoreApp is an app a computer can add.
type StoreApp struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	// Maker is set when the app comes from its own maker, as the store
	// checked: their website, or their account's name.
	Maker string `json:"maker,omitempty"`
}

// Pointer is a pointer event. X and Y are shares of the window, 0 to 1.
type Pointer struct {
	Kind   string  `json:"kind"` // move, down, up, drag
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Button int     `json:"button"`
	Clicks int     `json:"clicks"`
	Flags  uint64  `json:"flags"`
}

// Message is one message, by name. The shape is the one Swift gives an enum:
// {"open":{"bundleID":"..."}}, with "_0" for a value without a name.
type Message struct {
	Name string
	Body json.RawMessage
}

// Args are every named value a message can carry.
type Args struct {
	BundleID string  `json:"bundleID"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	DX       float64 `json:"dx"`
	DY       float64 `json:"dy"`
	Code     uint16  `json:"code"`
	Down     bool    `json:"down"`
	Flags    uint64  `json:"flags"`
	Text     string  `json:"text"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Scale    float64 `json:"scale"`
	Name     string  `json:"name"`
	Data     []byte  `json:"data"`
}

// Args reads the named values.
func (m Message) Args() (a Args) { _ = json.Unmarshal(m.Body, &a); return a }

// Value reads the unnamed value into v.
func (m Message) Value(v any) bool {
	var u struct {
		V json.RawMessage `json:"_0"`
	}
	return json.Unmarshal(m.Body, &u) == nil && json.Unmarshal(u.V, v) == nil
}

// Picture is one compressed picture: its codec's parameter sets when it
// stands on its own, and its data with each part led by a 4-byte length.
type Picture struct {
	Codec         byte
	Time          float64
	Width, Height int
	Setup         [][]byte
	Data          []byte
}

// Link sends and receives over a connection. Sends may come from anywhere.
type Link struct {
	c  net.Conn
	mu sync.Mutex
	// Sound is called with each moment of sound, in order, while receiving.
	Sound func([]byte)
}

func NewLink(c net.Conn) *Link { return &Link{c: c} }
func (l *Link) Close()         { l.c.Close() }

func (l *Link) write(kind byte, parts ...[]byte) error {
	n := 1
	for _, p := range parts {
		n += len(p)
	}
	head := binary.BigEndian.AppendUint32(make([]byte, 0, 5), uint32(n))
	bufs := append(net.Buffers{append(head, kind)}, parts...)
	l.mu.Lock()
	defer l.mu.Unlock()
	// Somebody who stopped reading must not hold this computer up for ever.
	_ = l.c.SetWriteDeadline(time.Now().Add(20 * time.Second))
	_, err := bufs.WriteTo(l.c)
	if err != nil {
		l.c.Close()
	}
	return err
}

// Send sends a message with named values, or none.
func (l *Link) Send(name string, v map[string]any) error {
	if v == nil {
		v = map[string]any{}
	}
	b, err := json.Marshal(map[string]any{name: v})
	if err != nil {
		return err
	}
	return l.write(kindMessage, b)
}

// SendValue sends a message with one unnamed value.
func (l *Link) SendValue(name string, v any) error { return l.Send(name, map[string]any{"_0": v}) }

// SendPicture sends one picture.
func (l *Link) SendPicture(p Picture) error {
	h := []byte{p.Codec}
	h = binary.BigEndian.AppendUint64(h, math.Float64bits(p.Time))
	h = binary.BigEndian.AppendUint32(h, uint32(p.Width))
	h = binary.BigEndian.AppendUint32(h, uint32(p.Height))
	h = append(h, byte(len(p.Setup)))
	for _, s := range p.Setup {
		h = append(binary.BigEndian.AppendUint32(h, uint32(len(s))), s...)
	}
	return l.write(kindPicture, h, p.Data)
}

// SendSound sends a moment of sound: its form, which is always 0 for 48 kHz
// stereo in 16-bit little-endian samples, and the samples.
func (l *Link) SendSound(b []byte) error { return l.write(kindSound, []byte{0}, b) }

// Receive returns the next message or picture. Sound goes to l.Sound, if
// that is set.
func (l *Link) Receive() (*Message, *Picture, error) {
	for {
		var h [5]byte
		if _, err := io.ReadFull(l.c, h[:]); err != nil {
			return nil, nil, err
		}
		n := binary.BigEndian.Uint32(h[:4])
		if n < 1 || n > largest {
			return nil, nil, errors.New("appwindow: bad length")
		}
		b := make([]byte, n-1)
		if _, err := io.ReadFull(l.c, b); err != nil {
			return nil, nil, err
		}
		switch h[4] {
		case kindMessage:
			var m map[string]json.RawMessage
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			for k, v := range m {
				return &Message{k, v}, nil, nil
			}
		case kindPicture:
			if p, ok := readPicture(b); ok {
				return nil, p, nil
			}
		case kindSound:
			if l.Sound != nil && len(b) > 1 && b[0] == 0 {
				l.Sound(b[1:])
			}
		}
	}
}

const (
	maxSide   = 1 << 14
	maxPixels = 64 << 20 // twice an 8K screen
)

func readPicture(b []byte) (*Picture, bool) {
	if len(b) < 18 {
		return nil, false
	}
	p := &Picture{Codec: b[0], Time: math.Float64frombits(binary.BigEndian.Uint64(b[1:])),
		Width: int(binary.BigEndian.Uint32(b[9:])), Height: int(binary.BigEndian.Uint32(b[13:]))}
	// Another computer says these: a picture no screen has would take all
	// the memory here.
	if p.Width < 2 || p.Height < 2 || p.Width > maxSide || p.Height > maxSide || p.Width*p.Height > maxPixels {
		return nil, false
	}
	sets := int(b[17])
	if sets > 8 {
		return nil, false
	}
	b = b[18:]
	for range sets {
		if len(b) < 4 {
			return nil, false
		}
		n := binary.BigEndian.Uint32(b)
		if n == 0 || n > 1<<16-1 || uint64(n) > uint64(len(b)-4) {
			return nil, false
		}
		p.Setup = append(p.Setup, b[4:4+n])
		b = b[4+n:]
	}
	if len(b) == 0 {
		return nil, false
	}
	p.Data = b
	return p, true
}
