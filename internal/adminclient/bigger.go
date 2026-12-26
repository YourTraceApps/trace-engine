package adminclient

import (
	"context"
	"net/http"
)

// BiggerModel is a model too big for this computer's memory that it can run
// with its storage's help. LicenseURL is set when the person should read
// the licence before using it for business.
type BiggerModel struct {
	Name           string `json:"name"`
	Title          string `json:"title"`
	SizeBytes      int64  `json:"size_bytes"`
	WordsPerSecond int    `json:"words_per_second"`
	License        string `json:"license"`
	LicenseURL     string `json:"license_url"`
	Installed      bool   `json:"installed"`
}

// Bigger is the Models page's bigger models. Ready is true once this
// computer has been checked; Stage is set while it is being checked.
type Bigger struct {
	Supported       bool          `json:"supported"`
	Ready           bool          `json:"ready"`
	SetupMB         int           `json:"setup_mb"`
	Stage           string        `json:"stage"`
	Percent         float64       `json:"percent"`
	Error           string        `json:"error"`
	Models          []BiggerModel `json:"models"`
	Downloading     string        `json:"downloading"`
	DownloadPercent float64       `json:"download_percent"`
	InUse           string        `json:"in_use"`
}

// Bigger says what is offered, without starting anything.
func (c *Client) Bigger(ctx context.Context) (Bigger, error) {
	var b Bigger
	return b, c.call(ctx, http.MethodGet, "/admin/bigger", nil, &b)
}

// BiggerDo runs one of "check", "cancel", "download" and "delete". model is
// for the last two; licenseRead says the person was shown its licence.
func (c *Client) BiggerDo(ctx context.Context, action, model string, licenseRead bool) error {
	return c.call(ctx, http.MethodPost, "/admin/bigger/"+action, map[string]any{"model": model, "license_read": licenseRead}, nil)
}
