package tool

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultImageTimeout bounds one image request; generation is slow but must not hang a turn.
	DefaultImageTimeout = 3 * time.Minute

	costDecimals = 4
	// costSmallDecimals shows a cost that rounds to zero at costDecimals; a cost below its resolution is omitted.
	costSmallDecimals = 6
	dataScheme        = "data:"
	base64Marker      = ";base64,"
	base64Padding     = "="
	asciiSpace        = " \t\n\f\r"
	urlSafeBase64     = "-_"
)

// imageExts are the file extensions that match each format the image tool writes; the first is named in hints.
var imageExts = map[string][]string{
	MIMEPNG:  {".png"},
	MIMEJPEG: {".jpg", ".jpeg"},
	MIMEWebP: {".webp"},
}

// Generate is the image tool: it asks an OpenAI-compatible images endpoint for one image and writes it to a file.
type Generate struct {
	Cwd     string
	BaseURL string
	Model   string
	// Headers and APIKey are called per request, so no secret is kept in the snapshot.
	Headers func() map[string]string
	APIKey  func() (string, error)
	// Timeout of zero means DefaultImageTimeout.
	Timeout time.Duration
	// MaxResponse of zero means imageMaxResponse bytes.
	MaxResponse int
	// Problem is a configuration error; when set every call fails with it and sends nothing.
	Problem string
}

type generateArgs struct {
	Prompt      string `json:"prompt"`
	Path        string `json:"path"`
	AspectRatio string `json:"aspect_ratio"`
	Reference   string `json:"reference"`
}

func (Generate) Name() string { return ImageName }

func (Generate) Description() string {
	return "Generate an image from a prompt and write it to path; every call costs provider credits. reference edits or builds on an existing image."
}

func (Generate) Schema() Schema {
	return Schema{
		Properties: map[string]Property{
			ArgPrompt:      {Type: TypeString},
			ArgPath:        {Type: TypeString, Description: "where to write the image"},
			ArgAspectRatio: {Type: TypeString, Description: "for example 16:9"},
			ArgReference:   {Type: TypeString, Description: "path to a PNG, JPEG or WebP image to edit or build on"},
		},
		Required: []string{ArgPrompt, ArgPath},
	}
}

// Run does every check that can fail locally before the paid request, and takes the
// path lock only afterwards so a slow provider does not block other writers.
func (t Generate) Run(ctx context.Context, call Call) Result {
	if t.Problem != "" {
		return errorf("%s", t.Problem)
	}
	var a generateArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	path := resolvePath(t.Cwd, a.Path)
	if err := checkRegular(path, a.Path, true); err != nil {
		return errorf("%v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return errorf("%v", err)
	}
	if err := checkWritable(path); err != nil {
		return errorf("%v", err)
	}
	body := imageRequest{Model: t.Model, Prompt: a.Prompt, N: imageCount, AspectRatio: a.AspectRatio}
	if a.Reference != "" {
		ref, err := referenceURL(resolvePath(t.Cwd, a.Reference))
		if err != nil {
			return errorf("reference %s: %v", a.Reference, err)
		}
		body.InputReferences = []inputReference{{Type: inputReferenceType, ImageURL: imageURL{URL: ref}}}
	}
	key := ""
	if t.APIKey != nil {
		var err error
		if key, err = t.APIKey(); err != nil {
			return errorf("%v", err)
		}
	}
	resp, err := t.post(ctx, key, body)
	if err != nil {
		return errorf("%v", err)
	}
	data, mime, err := decodeImage(resp.firstImage())
	if err != nil {
		return errorf("%v", err)
	}
	defer lockPath(path)()
	if err := checkRegular(path, a.Path, true); err != nil {
		return errorf("%v", err)
	}
	if err := writeAtomic(path, data); err != nil {
		return errorf("%v", err)
	}
	return Result{Text: describeWritten(a.Path, mime, len(data), resp.Usage.Cost)}
}

// referenceURL reads an image file the provider accepts as it is and returns it as a data URL.
func referenceURL(path string) (string, error) {
	data, err := ReadImageFile(path)
	if err != nil {
		return "", err
	}
	mime := SniffImage(data)
	if !slices.Contains(passThroughMIMEs, mime) {
		return "", errors.New("not a PNG, JPEG or WebP image")
	}
	return dataScheme + mime + base64Marker + base64.StdEncoding.EncodeToString(data), nil
}

// decodeImage decodes the first entry's data, a data URL or bare base64, and checks it is an image.
func decodeImage(b64 string) ([]byte, string, error) {
	if b64 == "" {
		return nil, "", errors.New("the image provider returned no image data")
	}
	data, err := decodeBase64(b64)
	if err != nil {
		return nil, "", fmt.Errorf("the image provider returned invalid image data: %v; nothing was written", err)
	}
	mime := SniffImage(data)
	if !slices.Contains(passThroughMIMEs, mime) {
		return nil, "", errors.New("the image provider returned data that is not a PNG, JPEG or WebP image; nothing was written")
	}
	return data, mime, nil
}

// decodeBase64 is lenient because the image is already paid for: standard or URL-safe alphabet,
// padding optional, ASCII whitespace ignored.
func decodeBase64(s string) ([]byte, error) {
	if strings.HasPrefix(s, dataScheme) {
		_, rest, ok := strings.Cut(s, base64Marker)
		if !ok {
			return nil, errors.New("data URL is not base64 encoded")
		}
		s = rest
	}
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(asciiSpace, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, base64Padding)
	if strings.ContainsAny(s, urlSafeBase64) {
		return base64.RawURLEncoding.DecodeString(s)
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// checkWritable creates and removes the temp file writeAtomic would create, so a directory that
// refuses the write fails before the paid request.
func checkWritable(path string) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	tmp, err := createTemp(path)
	if err != nil {
		return err
	}
	_ = tmp.Close()
	return os.Remove(tmp.Name())
}

func describeWritten(path, mime string, size int, cost float64) string {
	s := fmt.Sprintf("wrote %s (%s, %d bytes)", path, mime, size)
	if c := formatCost(cost); c != "" {
		s += ", cost $" + c
	}
	if exts := imageExts[mime]; !slices.Contains(exts, strings.ToLower(filepath.Ext(path))) {
		s += fmt.Sprintf(". The file name does not end in %s although the data is %s.", exts[0], mime)
	}
	return s
}

// formatCost uses more decimals only when costDecimals would round a positive cost to zero, and
// returns "" for a cost that is not positive or too small to print.
func formatCost(cost float64) string {
	if cost <= 0 {
		return ""
	}
	for _, d := range []int{costDecimals, costSmallDecimals} {
		if s := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(cost, 'f', d, 64), "0"), "."); s != "0" {
			return s
		}
	}
	return ""
}
