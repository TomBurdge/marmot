package hoglake

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

const (
	requestTimeout = 30 * time.Second
	maxRetries     = 3
	maxRetryAfter  = 30 * time.Second
)

// sleep waits between retries; tests replace it.
var sleep = sleepCtx

// sleepCtx waits d, or returns as soon as ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// API objects, as hoglake's openapi.yaml returns them. Fields the spec does
// not require are pointers, so "absent" is not mistaken for zero.

type catalogInfo struct {
	Name                 string     `json:"name"`
	DataPath             string     `json:"data_path"`
	HeadSnapshotID       int64      `json:"head_snapshot_id"`
	EarliestSnapshotTime *time.Time `json:"earliest_snapshot_time"`
	OldestSnapshotTime   *time.Time `json:"oldest_snapshot_time"`
	TableCount           *int64     `json:"table_count"`
	LiveRows             *int64     `json:"live_rows"`
	LiveSizeBytes        *int64     `json:"live_size_bytes"`
}

type namespaceInfo struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
}

type tableSummary struct {
	Name          string  `json:"name"`
	TableUUID     string  `json:"table_uuid"`
	Comment       *string `json:"comment"`
	RecordCount   int64   `json:"record_count"`
	FileCount     int64   `json:"file_count"`
	FileSizeBytes int64   `json:"file_size_bytes"`
	SnapshotCount int64   `json:"snapshot_count"`
}

type tableInfo struct {
	Name          string            `json:"name"`
	Namespace     string            `json:"namespace"`
	TableUUID     string            `json:"table_uuid"`
	Comment       *string           `json:"comment"`
	Properties    map[string]string `json:"properties"`
	Columns       []column          `json:"columns"`
	PartitionSpec *partitionSpec    `json:"partition_spec"`
	SortSpec      *sortSpec         `json:"sort_spec"`
}

type column struct {
	FieldID    int64          `json:"field_id"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	TypeParams map[string]any `json:"type_params"`
	Nullable   *bool          `json:"nullable"`
	Comment    *string        `json:"comment"`
	Children   []column       `json:"children"`
}

type partitionSpec struct {
	Fields []partitionField `json:"fields"`
}

type partitionField struct {
	SourceFieldID  int64  `json:"source_field_id"`
	Transform      string `json:"transform"`
	TransformParam *int64 `json:"transform_param"`
}

type sortSpec struct {
	Fields []sortField `json:"fields"`
}

type sortField struct {
	SourceFieldID int64  `json:"source_field_id"`
	Direction     string `json:"direction"`
	NullOrder     string `json:"null_order"`
}

type viewInfo struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	ViewUUID  string `json:"view_uuid"`
	Dialect   string `json:"dialect"`
	SQL       string `json:"sql"`
}

// httpError is an error answer from hoglake. Code and Message come from its
// ApiError body ({"error": code, "detail": message}) when it parses.
type httpError struct {
	Status  int
	Code    string
	Message string
}

func (e *httpError) Error() string {
	msg := fmt.Sprintf("hoglake answered %d", e.Status)
	if e.Code != "" {
		msg += " " + e.Code
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

func newHTTPError(status int, body []byte) *httpError {
	var apiErr struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
		return &httpError{Status: status, Code: apiErr.Error, Message: apiErr.Detail}
	}
	const maxBody = 200
	if len(body) > maxBody {
		body = body[:maxBody]
	}
	return &httpError{Status: status, Message: string(body)}
}

// isGone reports whether err is hoglake saying the object no longer exists,
// so discovery may leave it out without failing the run. Only hoglake's own
// 404 (an ApiError body, so Code is set) counts: a gateway's 404 mid-run would
// otherwise read as "gone" and the asset would be withdrawn. Every other
// failure, a 403 included, fails the run (R-PLUGIN-8).
func isGone(err error) bool {
	var he *httpError
	return errors.As(err, &he) && he.Code != "" && he.Status == http.StatusNotFound
}

// client talks to one hoglake server. It only ever sends GET.
type client struct {
	baseURL      string
	token        string
	unauthorized string // how a 401 is explained, by auth mode
	httpClient   *http.Client
}

func newClient(ctx context.Context, cfg *Config) *client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !cfg.VerifySSL {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // user opted out of verification
	}
	httpClient := &http.Client{Timeout: requestTimeout, Transport: transport}

	c := &client{baseURL: cfg.Host + "/v1", httpClient: httpClient}
	switch {
	case cfg.Token != "":
		c.token = cfg.Token
		c.unauthorized = "check the token"
	case cfg.TokenURI != "":
		cc := clientcredentials.Config{TokenURL: cfg.TokenURI, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret}
		if cfg.Audience != "" {
			cc.EndpointParams = url.Values{"audience": {cfg.Audience}}
		}
		// verify_ssl is about hoglake only: token fetches carry the client
		// secret, so they always verify the identity provider's certificate.
		tokenClient := &http.Client{Timeout: requestTimeout, Transport: http.DefaultTransport.(*http.Transport).Clone()}
		tokens := cc.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, tokenClient))
		c.httpClient = &http.Client{Timeout: requestTimeout, Transport: &oauth2.Transport{Source: tokens, Base: transport}}
		c.unauthorized = "check the client credentials"
	default:
		c.unauthorized = "the server requires a token and none is configured"
	}
	return c
}

func (c *client) listCatalogs(ctx context.Context) ([]catalogInfo, error) {
	var out []catalogInfo
	return out, c.get(ctx, "/catalogs", nil, &out)
}

func (c *client) listNamespaces(ctx context.Context, catalog string) ([]namespaceInfo, error) {
	var out []namespaceInfo
	return out, c.get(ctx, "/catalogs/"+url.PathEscape(catalog)+"/namespaces", nil, &out)
}

func (c *client) listTables(ctx context.Context, catalog, namespace string) ([]tableSummary, error) {
	var out []tableSummary
	return out, c.get(ctx, namespacePath(catalog, namespace)+"/tables", nil, &out)
}

func (c *client) getTable(ctx context.Context, catalog, namespace, table string) (*tableInfo, error) {
	var out tableInfo
	path := namespacePath(catalog, namespace) + "/tables/" + url.PathEscape(table)
	// totals=false: the identity read; the counts already came with the table list.
	if err := c.get(ctx, path, url.Values{"totals": {"false"}}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *client) listViews(ctx context.Context, catalog, namespace string) ([]viewInfo, error) {
	var out []viewInfo
	return out, c.get(ctx, namespacePath(catalog, namespace)+"/views", nil, &out)
}

func namespacePath(catalog, namespace string) string {
	return "/catalogs/" + url.PathEscape(catalog) + "/namespaces/" + url.PathEscape(namespace)
}

// get sends one GET and decodes the JSON answer into out. 429, 5xx and
// transport failures are retried up to maxRetries times; anything else
// returns at once.
func (c *client) get(ctx context.Context, path string, query url.Values, out any) error {
	reqURL := c.baseURL + path
	if len(query) > 0 {
		reqURL += "?" + query.Encode()
	}
	for attempt := 0; ; attempt++ {
		retry, after, err := c.try(ctx, reqURL, out)
		if err == nil || !retry || attempt == maxRetries {
			return err
		}
		if after <= 0 {
			after = time.Second << attempt
		}
		if err := sleep(ctx, after); err != nil {
			return err
		}
	}
}

// try makes one attempt. retry says whether the failure is transient; after
// is the server's Retry-After, or 0 for the default backoff.
func (c *client) try(ctx context.Context, reqURL string, out any) (retry bool, after time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return false, 0, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, 0, ctx.Err()
		}
		var tokenErr *oauth2.RetrieveError
		if errors.As(err, &tokenErr) {
			return false, 0, fmt.Errorf("fetching a token from token_uri: %w", tokenErr)
		}
		return true, 0, fmt.Errorf("requesting %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return true, 0, fmt.Errorf("reading response from %s: %w", req.URL.Path, err)
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return false, 0, fmt.Errorf("hoglake rejected the request (401): %s: %w", c.unauthorized, newHTTPError(resp.StatusCode, body))
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return true, retryAfter(resp.Header.Get("Retry-After")), newHTTPError(resp.StatusCode, body)
	case resp.StatusCode >= 400:
		return false, 0, newHTTPError(resp.StatusCode, body)
	}

	if err := json.Unmarshal(body, out); err != nil {
		return false, 0, fmt.Errorf("parsing response from %s: %w", req.URL.Path, err)
	}
	return false, 0, nil
}

// retryAfter reads a Retry-After header given in seconds, capped at
// maxRetryAfter. Anything else means "use the default backoff".
func retryAfter(header string) time.Duration {
	secs, err := strconv.Atoi(header)
	if err != nil || secs <= 0 {
		return 0
	}
	if secs >= int(maxRetryAfter/time.Second) { // compare before multiplying, so a huge value can't overflow
		return maxRetryAfter
	}
	return time.Duration(secs) * time.Second
}
