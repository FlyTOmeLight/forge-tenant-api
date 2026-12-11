// Package tenantv1 provides the trusted service API for Forge tenant authorization.
package tenantv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	frameworksdk "github.com/FlyTOmeLight/server-go/sdk"
)

// ListAccessEvents returns at most 200 events per page, each with fixed-size
// fields, a tenant ID and an action name. Leave ample room for a full page.
const maxTenantResponse = 1 << 20

type Config struct {
	Endpoint string

	// ServiceAPIKey is this service's own forge-tenant API key.
	ServiceAPIKey string

	// Timeout defaults to 15 seconds. Calls also respect their context deadline.
	Timeout time.Duration
}

type Client struct {
	endpoint      string
	serviceAPIKey string
	transport     *http.Client
}

func New(config Config) (*Client, error) {
	endpoint, err := normalizeEndpoint(config.Endpoint)
	if err != nil {
		return nil, err
	}
	if len(config.ServiceAPIKey) < 32 || strings.ContainsAny(config.ServiceAPIKey, "\r\n") {
		return nil, errors.New(
			"tenant SDK service API key must contain at least 32 characters and no line breaks",
		)
	}
	if config.Timeout < 0 {
		return nil, errors.New("tenant SDK timeout must not be negative")
	}
	if config.Timeout == 0 {
		config.Timeout = 15 * time.Second
	}
	return &Client{
		endpoint:      endpoint,
		serviceAPIKey: config.ServiceAPIKey,
		transport:     newServiceHTTPClient(config.Timeout),
	}, nil
}

func normalizeEndpoint(raw string) (string, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Host == "" || !allowedEndpointScheme(endpoint) ||
		endpoint.User != nil ||
		endpoint.RawQuery != "" ||
		endpoint.Fragment != "" {
		return "", errors.New(
			"tenant SDK endpoint must be an absolute HTTPS URL, or HTTP for a loopback host, without credentials, query or fragment",
		)
	}
	return strings.TrimRight(raw, "/"), nil
}

// Close releases the client's connections after its callers have finished.
func (c *Client) Close() error {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	return nil
}

// allowedEndpointScheme accepts HTTPS to any host. Plain HTTP is accepted only
// for a loopback host, so service API keys never travel in cleartext to a
// remote peer.
func allowedEndpointScheme(endpoint *url.URL) bool {
	switch endpoint.Scheme {
	case "https":
		return true
	case "http":
		host := endpoint.Hostname()
		return host == "localhost" || net.ParseIP(host).IsLoopback()
	default:
		return false
	}
}

// Error is an HTTP failure. Network and context errors keep their original identity.
type Error struct {
	Status                   int
	Code, Message, RequestID string
}

func (e *Error) Error() string {
	return fmt.Sprintf("tenant API: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
}

func (c *Client) call(ctx context.Context, method, path string, body, result any) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, payload)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.serviceAPIKey)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.transport.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxTenantResponse+1))
	if err != nil {
		return err
	}
	if len(data) > maxTenantResponse {
		return fmt.Errorf("tenant API response exceeds %d bytes", maxTenantResponse)
	}
	if response.StatusCode != http.StatusOK {
		return decodeErrorResponse(data, response.StatusCode, response.Header)
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("decode tenant API response: %w", err)
	}
	// A JSON null is not a successful service response.
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("tenant API returned a null response")
	}
	return nil
}

func decodeErrorResponse(data []byte, status int, header http.Header) *Error {
	// Forge's existing API wraps the framework error in an error property.
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	payload := data
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Error) > 0 {
		payload = envelope.Error
	}
	detail := frameworksdk.DecodeError(status, bytes.NewReader(payload))
	id := detail.RequestID
	if id == "" && header != nil {
		id = header.Get("Request-ID")
	}
	return &Error{Status: detail.Status, Code: detail.Code, Message: detail.Message, RequestID: id}
}
