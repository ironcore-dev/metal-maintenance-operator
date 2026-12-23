// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

// Package bmcmultistep executes MULTISTEP BMC settings (GET → POST or PATCH → GET) in the
// operator, using only the generic "POST <uri>" and "PATCH <uri>" operations of the bmc client.
package bmcmultistep

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	neturl "net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	"github.com/stmcginnis/gofish/schemas"
)

// Method is the settings key prefix for MULTISTEP definitions: "MULTISTEP <name>".
const Method = "MULTISTEP"

// Supported step conditions.
const (
	WhenNotFound  = "NotFound"
	WhenDifferent = "Different"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// Setting describes how a readable resource is verified, created, and updated.
// Only the fixed workflow GET → POST (NotFound) or PATCH (Different) → GET is supported.
type Setting struct {
	Verify         Verify          `json:"verify"`
	ErrorDetection *ErrorDetection `json:"errorDetection,omitempty"`
	Steps          []Step          `json:"steps"`
}

// ErrorDetection configures how the client identifies a "not found" condition.
// When omitted, only HTTP 404 is treated as "not found" (default behavior).
type ErrorDetection struct {
	// HTTPStatusCodes lists HTTP status codes that indicate the resource does not exist.
	// Default: [404] when omitted or empty.
	HTTPStatusCodes []int `json:"httpStatusCodes,omitempty"`
	// BodyContains lists substrings; if the error message contains any of them,
	// the error is treated as "not found". Matching is case-insensitive.
	BodyContains []string `json:"bodyContains,omitempty"`
}

// Verify reads the target resource and compares it with the expected fields.
type Verify struct {
	Method   string         `json:"method"`
	URI      string         `json:"uri"`
	Expected map[string]any `json:"expected"`
}

// Step is a write request executed when its condition matches.
type Step struct {
	When   string         `json:"when"`
	Method string         `json:"method"`
	URI    string         `json:"uri"`
	Body   map[string]any `json:"body"`
}

// IsKey reports whether a settings key is a MULTISTEP key.
func IsKey(key string) bool {
	return strings.HasPrefix(key, Method+" ")
}

// VerifyURI extracts the verify.uri from a MULTISTEP definition without full validation.
// Returns an empty string if the definition cannot be parsed or has no verify.uri.
func VerifyURI(value string) string {
	var partial struct {
		Verify struct {
			URI string `json:"uri"`
		} `json:"verify"`
	}
	if err := json.Unmarshal([]byte(value), &partial); err != nil {
		return ""
	}
	return partial.Verify.URI
}

// Parse validates a MULTISTEP definition before any BMC request.
func Parse(name string, data []byte) (Setting, error) {
	var setting Setting
	if !namePattern.MatchString(name) {
		return setting, fmt.Errorf("%s name %q must be 1-63 characters of letters, digits, '.', '_' or '-'", Method, name)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&setting); err != nil {
		return setting, fmt.Errorf("invalid %s JSON: %w", Method, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return setting, fmt.Errorf("%s value must contain exactly one JSON object", Method)
	}
	if setting.Verify.Method != http.MethodGet {
		return setting, fmt.Errorf("verify.method must be %s", http.MethodGet)
	}
	if !isResourcePath(setting.Verify.URI) {
		return setting, fmt.Errorf("verify.uri must be an absolute resource path without host, query, or fragment")
	}
	if len(setting.Verify.Expected) == 0 {
		return setting, fmt.Errorf("verify.expected must be a non-empty object")
	}
	if err := validateErrorDetection(setting.ErrorDetection); err != nil {
		return setting, err
	}
	if len(setting.Steps) != 2 {
		return setting, fmt.Errorf("steps must contain exactly one %s POST and one %s PATCH step", WhenNotFound, WhenDifferent)
	}
	seen := map[string]bool{}
	for i, step := range setting.Steps {
		switch {
		case step.When == WhenNotFound && step.Method == http.MethodPost:
		case step.When == WhenDifferent && step.Method == http.MethodPatch:
			if step.URI != setting.Verify.URI {
				return setting, fmt.Errorf("steps[%d]: %s PATCH uri must equal verify.uri", i, WhenDifferent)
			}
		default:
			return setting, fmt.Errorf("steps[%d]: unsupported combination when=%q method=%q; supported are %s/POST and %s/PATCH",
				i, step.When, step.Method, WhenNotFound, WhenDifferent)
		}
		if seen[step.When] {
			return setting, fmt.Errorf("steps[%d]: duplicate condition %q", i, step.When)
		}
		seen[step.When] = true
		if !isResourcePath(step.URI) {
			return setting, fmt.Errorf("steps[%d]: uri must be an absolute resource path without host, query, or fragment", i)
		}
		if len(step.Body) == 0 {
			return setting, fmt.Errorf("steps[%d]: body must be a non-empty object", i)
		}
	}
	return setting, nil
}

// ParseKey parses the definition stored under a "MULTISTEP <name>" key.
func ParseKey(key string, value any) (Setting, error) {
	raw, ok := value.(string)
	if !ok {
		return Setting{}, fmt.Errorf("%s value must be a JSON string, got %T", Method, value)
	}
	return Parse(strings.TrimPrefix(key, Method+" "), []byte(raw))
}

func (s Setting) step(when string) Step {
	for _, step := range s.Steps {
		if step.When == when {
			return step
		}
	}
	return Step{}
}

func isResourcePath(uri string) bool {
	parsed, err := neturl.ParseRequestURI(uri)
	return err == nil && strings.HasPrefix(uri, "/") && !strings.HasPrefix(uri, "//") &&
		!strings.ContainsAny(uri, "?#") && !parsed.IsAbs() && parsed.Host == "" && parsed.Path != "/"
}

func validateErrorDetection(ed *ErrorDetection) error {
	if ed == nil {
		return nil
	}
	for _, code := range ed.HTTPStatusCodes {
		if code < 400 || code > 599 {
			return fmt.Errorf("errorDetection.httpStatusCodes: %d is not a valid error status code (must be 4xx or 5xx)", code)
		}
	}
	for i, pattern := range ed.BodyContains {
		if strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("errorDetection.bodyContains[%d]: empty patterns are not allowed", i)
		}
	}
	return nil
}

// Client wraps a bmc.BMC and executes MULTISTEP keys itself. All other keys and
// methods are passed through unchanged.
type Client struct {
	bmc.BMC
}

// Wrap returns a client that handles MULTISTEP keys on top of inner.
func Wrap(inner bmc.BMC) *Client {
	return &Client{BMC: inner}
}

// GetBMCAttributeValues returns the definition for a MULTISTEP key when the verify target
// matches verify.expected and "" otherwise (including when the target does not exist).
func (c *Client) GetBMCAttributeValues(ctx context.Context, req bmc.GetBMCAttributeValuesRequest) (schemas.SettingsAttributes, error) {
	multiStep, other := split(req.Attributes)
	if len(multiStep) == 0 {
		return c.BMC.GetBMCAttributeValues(ctx, req)
	}
	result := schemas.SettingsAttributes{}
	var errs []error
	if len(other) > 0 {
		otherReq := req
		otherReq.Attributes = other
		values, err := c.BMC.GetBMCAttributeValues(ctx, otherReq)
		maps.Copy(result, values)
		if err != nil {
			errs = append(errs, err)
		}
	}
	for key, value := range multiStep {
		setting, err := ParseKey(key, value)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid %s attribute %s: %w", Method, key, err))
			continue
		}
		_, matches, err := c.classify(ctx, req.UUID, setting)
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to read %s verify target for %s: %w", Method, key, err))
			continue
		}
		if matches {
			result[key] = value
		} else {
			result[key] = ""
		}
	}
	return result, errors.Join(errs...)
}

// SetBMCAttributesImmediately runs the MULTISTEP workflow for each MULTISTEP key:
// GET the target; POST when missing, PATCH when different, nothing when matching;
// then GET again and require the target to match verify.expected.
func (c *Client) SetBMCAttributesImmediately(ctx context.Context, bmcUUID string, attributes schemas.SettingsAttributes) (map[string]bmc.ApplyResult, error) {
	multiStep, other := splitAttributes(attributes)
	if len(multiStep) == 0 {
		return c.BMC.SetBMCAttributesImmediately(ctx, bmcUUID, attributes)
	}
	results := map[string]bmc.ApplyResult{}
	var errs []error
	if len(other) > 0 {
		otherResults, err := c.BMC.SetBMCAttributesImmediately(ctx, bmcUUID, other)
		maps.Copy(results, otherResults)
		if err != nil {
			errs = append(errs, err)
		}
	}
	for key, value := range multiStep {
		setting, err := ParseKey(key, value)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid %s attribute %s: %w", Method, key, err))
			continue
		}
		result, err := c.apply(ctx, bmcUUID, setting)
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to apply %s attribute %s: %w", Method, key, err))
			continue
		}
		results[key] = result
	}
	return results, errors.Join(errs...)
}

// CheckBMCAttributes validates only non-MULTISTEP keys with the inner client.
// MULTISTEP writes never require a BMC reset.
func (c *Client) CheckBMCAttributes(ctx context.Context, bmcUUID string, attrs schemas.SettingsAttributes) (bool, error) {
	multiStep, other := splitAttributes(attrs)
	if len(multiStep) == 0 {
		return c.BMC.CheckBMCAttributes(ctx, bmcUUID, attrs)
	}
	if len(other) == 0 {
		return false, nil
	}
	return c.BMC.CheckBMCAttributes(ctx, bmcUUID, other)
}

func (c *Client) apply(ctx context.Context, bmcUUID string, setting Setting) (bmc.ApplyResult, error) {
	targetURI := setting.Verify.URI

	// fetchETagAfterClassify fetches the ETag immediately after a classify call
	// to ensure it corresponds to the same body that was just verified.
	fetchETagAfterClassify := func() string {
		etags, err := c.FetchETags(ctx, []string{targetURI})
		if err != nil {
			return ""
		}
		return etags[targetURI]
	}

	exists, matches, err := c.classify(ctx, bmcUUID, setting)
	if err != nil {
		return bmc.ApplyResult{}, fmt.Errorf("failed to read verify target: %w", err)
	}

	if matches {
		// Resource already matches - fetch ETag immediately after verification
		etag := fetchETagAfterClassify()
		return bmc.ApplyResult{URI: targetURI, ETag: etag}, nil
	}

	// Resource needs to be created or updated
	step := setting.step(WhenDifferent)
	if !exists {
		step = setting.step(WhenNotFound)
	}
	body, err := json.Marshal(step.Body)
	if err != nil {
		return bmc.ApplyResult{}, fmt.Errorf("failed to encode %s body: %w", step.Method, err)
	}
	writeKey := step.Method + " " + step.URI
	if _, err := c.BMC.SetBMCAttributesImmediately(ctx, bmcUUID, schemas.SettingsAttributes{writeKey: string(body)}); err != nil {
		return bmc.ApplyResult{}, fmt.Errorf("%s step failed: %w", step.When, err)
	}

	// Verify the write succeeded
	if _, matches, err = c.classify(ctx, bmcUUID, setting); err != nil {
		return bmc.ApplyResult{}, fmt.Errorf("failed to verify target: %w", err)
	}
	if !matches {
		return bmc.ApplyResult{}, fmt.Errorf("verify target does not match verify.expected after %s step", step.When)
	}

	// Fetch ETag immediately after verification to ensure it corresponds to the verified body
	etag := fetchETagAfterClassify()
	return bmc.ApplyResult{URI: targetURI, ETag: etag}, nil
}

// classify reads verify.uri through the inner client's "PATCH <uri>" readback, which every
// vendor implementation answers with a GET and a recursive subset comparison.
func (c *Client) classify(ctx context.Context, bmcUUID string, setting Setting) (exists, matches bool, err error) {
	expected, err := json.Marshal(setting.Verify.Expected)
	if err != nil {
		return false, false, fmt.Errorf("failed to encode verify.expected: %w", err)
	}
	readKey := http.MethodPatch + " " + setting.Verify.URI
	values, err := c.BMC.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
		UUID:       bmcUUID,
		Attributes: map[string]string{readKey: string(expected)},
	})
	if err != nil {
		if isNotFoundError(err, setting.ErrorDetection) {
			return false, false, nil
		}
		return false, false, err
	}
	value, ok := values[readKey].(string)
	return true, ok && value == string(expected), nil
}

func isNotFoundError(err error, detection *ErrorDetection) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	// Determine which HTTP status codes indicate "not found"
	codes := []int{http.StatusNotFound} // Default: 404
	if detection != nil && len(detection.HTTPStatusCodes) > 0 {
		codes = detection.HTTPStatusCodes
	}

	// Check HTTP status code
	if slices.Contains(codes, redfishErr.HTTPReturnedStatusCode) {
		return true
	}

	// Check body patterns (case-insensitive) against Message field and full error string
	if detection != nil && len(detection.BodyContains) > 0 {
		// Check both the Message field and the full error string
		errTexts := []string{
			strings.ToLower(redfishErr.Message),
			strings.ToLower(redfishErr.Error()),
		}
		for _, pattern := range detection.BodyContains {
			lowerPattern := strings.ToLower(pattern)
			for _, text := range errTexts {
				if strings.Contains(text, lowerPattern) {
					return true
				}
			}
		}
	}

	return false
}

func split(attributes map[string]string) (multiStep, other map[string]string) {
	multiStep, other = map[string]string{}, map[string]string{}
	for k, v := range attributes {
		if IsKey(k) {
			multiStep[k] = v
		} else {
			other[k] = v
		}
	}
	return multiStep, other
}

func splitAttributes(attributes schemas.SettingsAttributes) (multiStep, other schemas.SettingsAttributes) {
	multiStep, other = schemas.SettingsAttributes{}, schemas.SettingsAttributes{}
	for k, v := range attributes {
		if IsKey(k) {
			multiStep[k] = v
		} else {
			other[k] = v
		}
	}
	return multiStep, other
}
