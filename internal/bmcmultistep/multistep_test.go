// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package bmcmultistep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	"github.com/stmcginnis/gofish/schemas"
)

func TestBMCMultiStep(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "BMC MULTISTEP Suite")
}

// fakeBMC simulates the generic "POST <uri>" / "PATCH <uri>" handling of the bmc client
// for a single resource.
type fakeBMC struct {
	bmc.BMC
	resource    map[string]any
	ignore      bool
	readErr     error
	readErrOnce bool // If true, readErr is cleared after first use
	writeErr    error
	requests    []string
	checked     []schemas.SettingsAttributes
	otherKeys   []string
}

func (f *fakeBMC) GetBMCAttributeValues(_ context.Context, req bmc.GetBMCAttributeValuesRequest) (schemas.SettingsAttributes, error) {
	result := schemas.SettingsAttributes{}
	for key, data := range req.Attributes {
		method, uri, _ := strings.Cut(key, " ")
		if method != http.MethodPatch {
			f.otherKeys = append(f.otherKeys, key)
			result[key] = data
			continue
		}
		f.requests = append(f.requests, "GET "+uri)
		if f.readErr != nil {
			err := f.readErr
			if f.readErrOnce {
				f.readErr = nil
			}
			return result, err
		}
		if f.resource == nil {
			return result, fmt.Errorf("failed to GET attribute %s: %w", key, &schemas.Error{HTTPReturnedStatusCode: http.StatusNotFound})
		}
		var expected map[string]any
		Expect(json.Unmarshal([]byte(data), &expected)).To(Succeed())
		if subset(f.resource, expected) {
			result[key] = data
		} else {
			result[key] = `{"other":"body"}`
		}
	}
	return result, nil
}

func (f *fakeBMC) SetBMCAttributesImmediately(_ context.Context, _ string, attrs schemas.SettingsAttributes) (map[string]bmc.ApplyResult, error) {
	results := map[string]bmc.ApplyResult{}
	for key, value := range attrs {
		method, uri, _ := strings.Cut(key, " ")
		if method != http.MethodPost && method != http.MethodPatch {
			f.otherKeys = append(f.otherKeys, key)
			results[key] = bmc.ApplyResult{URI: "/other"}
			continue
		}
		f.requests = append(f.requests, key)
		if f.writeErr != nil {
			return results, f.writeErr
		}
		if f.ignore {
			continue
		}
		var body map[string]any
		Expect(json.Unmarshal([]byte(value.(string)), &body)).To(Succeed())
		if f.resource == nil {
			f.resource = map[string]any{}
		}
		maps.Copy(f.resource, body)
		results[key] = bmc.ApplyResult{URI: uri}
	}
	return results, nil
}

func (f *fakeBMC) CheckBMCAttributes(_ context.Context, _ string, attrs schemas.SettingsAttributes) (bool, error) {
	f.checked = append(f.checked, attrs)
	return true, nil
}

func (f *fakeBMC) FetchETags(_ context.Context, uris []string) (map[string]string, error) {
	return map[string]string{uris[0]: `W/"etag"`}, nil
}

func subset(main, sub map[string]any) bool {
	for k, v := range sub {
		if !reflect.DeepEqual(main[k], v) {
			return false
		}
	}
	return true
}

var _ = Describe("MULTISTEP client", func() {
	const (
		targetURI = "/redfish/v1/Managers/1/Recipients/1"
		createURI = "/redfish/v1/Managers/1/Recipients"
		key       = Method + " syslog-1"
		payload   = `{"verify":{"method":"GET","uri":"` + targetURI + `","expected":{"Name":"desired"}},` +
			`"steps":[{"when":"NotFound","method":"POST","uri":"` + createURI + `","body":{"Id":"1","Name":"desired"}},` +
			`{"when":"Different","method":"PATCH","uri":"` + targetURI + `","body":{"Name":"desired"}}]}`
	)
	var (
		ctx   context.Context
		inner *fakeBMC
		c     *Client
	)

	BeforeEach(func() {
		ctx = context.Background()
		inner = &fakeBMC{resource: map[string]any{"Id": "1", "Name": "old", "Unmanaged": "keep"}}
		c = Wrap(inner)
	})

	apply := func() (map[string]bmc.ApplyResult, error) {
		return c.SetBMCAttributesImmediately(ctx, "uuid", schemas.SettingsAttributes{key: payload})
	}
	read := func() schemas.SettingsAttributes {
		values, err := c.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
			UUID: "uuid", Attributes: map[string]string{key: payload},
		})
		Expect(err).NotTo(HaveOccurred())
		return values
	}

	It("runs the NotFound POST step when the target is missing, then becomes a no-op", func() {
		inner.resource = nil
		Expect(read()).To(HaveKeyWithValue(key, ""))
		inner.requests = nil

		results, err := apply()
		Expect(err).NotTo(HaveOccurred())
		Expect(inner.requests).To(Equal([]string{"GET " + targetURI, "POST " + createURI, "GET " + targetURI}))
		Expect(results).To(HaveKeyWithValue(key, bmc.ApplyResult{URI: targetURI, ETag: `W/"etag"`}))

		inner.requests = nil
		_, err = apply()
		Expect(err).NotTo(HaveOccurred())
		Expect(inner.requests).To(Equal([]string{"GET " + targetURI}))
		Expect(read()).To(HaveKeyWithValue(key, payload))
	})

	It("runs the Different PATCH step on drift and keeps unmanaged fields", func() {
		Expect(read()).To(HaveKeyWithValue(key, ""))
		inner.requests = nil

		_, err := apply()
		Expect(err).NotTo(HaveOccurred())
		Expect(inner.requests).To(Equal([]string{"GET " + targetURI, "PATCH " + targetURI, "GET " + targetURI}))
		Expect(inner.resource).To(HaveKeyWithValue("Unmanaged", "keep"))
	})

	It("does not write after a read error other than NotFound", func() {
		inner.readErr = errors.Join(errors.New("boom"), &schemas.Error{HTTPReturnedStatusCode: http.StatusUnauthorized})
		_, err := apply()
		Expect(err).To(HaveOccurred())
		Expect(inner.requests).To(Equal([]string{"GET " + targetURI}))
	})

	It("surfaces a rejected write without trying the other step", func() {
		inner.writeErr = errors.New("412 precondition failed")
		results, err := apply()
		Expect(err).To(MatchError(ContainSubstring("Different step failed")))
		Expect(results).NotTo(HaveKey(key))
		Expect(inner.requests).To(Equal([]string{"GET " + targetURI, "PATCH " + targetURI}))
	})

	It("fails when the target still differs after a successful write", func() {
		inner.ignore = true
		results, err := apply()
		Expect(err).To(MatchError(ContainSubstring("does not match verify.expected")))
		Expect(results).NotTo(HaveKey(key))
	})

	It("passes non-MULTISTEP keys through to the inner client", func() {
		results, err := c.SetBMCAttributesImmediately(ctx, "uuid", schemas.SettingsAttributes{key: payload, "abc": "1"})
		Expect(err).NotTo(HaveOccurred())
		Expect(results).To(HaveKey("abc"))
		Expect(results).To(HaveKey(key))

		values, err := c.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
			Attributes: map[string]string{key: payload, "abc": "1"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(values).To(HaveKeyWithValue("abc", "1"))
		Expect(inner.otherKeys).To(Equal([]string{"abc", "abc"}))
	})

	It("validates only non-MULTISTEP keys with the inner client", func() {
		reset, err := c.CheckBMCAttributes(ctx, "uuid", schemas.SettingsAttributes{key: payload})
		Expect(err).NotTo(HaveOccurred())
		Expect(reset).To(BeFalse())
		Expect(inner.checked).To(BeEmpty())

		_, err = c.CheckBMCAttributes(ctx, "uuid", schemas.SettingsAttributes{key: payload, "abc": "1"})
		Expect(err).NotTo(HaveOccurred())
		Expect(inner.checked).To(Equal([]schemas.SettingsAttributes{{"abc": "1"}}))
	})

	DescribeTable("rejects invalid configuration before any BMC request",
		func(name, value string) {
			_, err := c.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
				Attributes: map[string]string{Method + " " + name: value},
			})
			Expect(err).To(HaveOccurred())
			Expect(inner.requests).To(BeEmpty())
		},
		Entry("URI used as name", targetURI, payload),
		Entry("unknown option", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[],"typo":true}`),
		Entry("non-GET verify", "p", `{"verify":{"method":"POST","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]}`),
		Entry("empty expected", "p", `{"verify":{"method":"GET","uri":"/a","expected":{}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]}`),
		Entry("missing PATCH step", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}}]}`),
		Entry("duplicate condition", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}}]}`),
		Entry("unsupported method", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"DELETE","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]}`),
		Entry("PATCH to another URI", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/b","body":{"x":1}}]}`),
		Entry("external POST URI", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"https://other.example/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]}`),
		Entry("query in verify URI", "p", `{"verify":{"method":"GET","uri":"/a?id=1","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a?id=1","body":{"x":1}}]}`),
		Entry("empty body", "p", `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]}`),
		Entry("multiple objects", "p", payload+` {}`),
	)

	Describe("errorDetection", func() {
		const payloadWithCustomDetection = `{
			"verify":{"method":"GET","uri":"` + targetURI + `","expected":{"Name":"desired"}},
			"errorDetection":{"httpStatusCodes":[404,410],"bodyContains":["ResourceNotFound","does not exist"]},
			"steps":[
				{"when":"NotFound","method":"POST","uri":"` + createURI + `","body":{"Id":"1","Name":"desired"}},
				{"when":"Different","method":"PATCH","uri":"` + targetURI + `","body":{"Name":"desired"}}
			]
		}`
		const keyCustom = Method + " custom-detection"

		It("treats custom HTTP status codes as NotFound and runs POST", func() {
			inner.resource = nil
			inner.requests = nil
			// 410 Gone should be treated as NotFound with custom errorDetection
			// Use readErrOnce so the first GET returns 410, then after POST the resource exists
			inner.readErr = fmt.Errorf("gone: %w", &schemas.Error{HTTPReturnedStatusCode: http.StatusGone})
			inner.readErrOnce = true

			results, err := c.SetBMCAttributesImmediately(ctx, "uuid", schemas.SettingsAttributes{keyCustom: payloadWithCustomDetection})
			Expect(err).NotTo(HaveOccurred())
			Expect(inner.requests).To(ContainElement("POST " + createURI))
			Expect(results).To(HaveKey(keyCustom))
		})

		It("treats body pattern match as NotFound (case-insensitive)", func() {
			// Test the isNotFoundError function directly via GetBMCAttributeValues
			inner.resource = nil
			inner.readErr = fmt.Errorf("error: %w", &schemas.Error{
				HTTPReturnedStatusCode: http.StatusInternalServerError,
				Message:                "The requested RESOURCENOTFOUND in system",
			})

			// With errorDetection containing "ResourceNotFound", this 500 should be treated as NotFound
			values, err := c.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
				UUID:       "uuid",
				Attributes: map[string]string{keyCustom: payloadWithCustomDetection},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(values).To(HaveKeyWithValue(keyCustom, "")) // Empty means not found/not matching
		})

		It("still defaults to 404 when errorDetection is omitted", func() {
			inner.resource = nil
			inner.readErr = nil
			inner.requests = nil
			// Standard 404 should still work without errorDetection
			results, err := apply()
			Expect(err).NotTo(HaveOccurred())
			Expect(inner.requests).To(ContainElement("POST " + createURI))
			Expect(results).To(HaveKey(key))
		})

		It("does not treat non-matching errors as NotFound", func() {
			inner.readErr = fmt.Errorf("auth failed: %w", &schemas.Error{
				HTTPReturnedStatusCode: http.StatusUnauthorized, // 401
				Message:                "Authentication required",
			})

			_, err := c.SetBMCAttributesImmediately(ctx, "uuid", schemas.SettingsAttributes{keyCustom: payloadWithCustomDetection})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to read verify target"))
		})

		DescribeTable("validates errorDetection configuration",
			func(value string, errSubstring string) {
				_, err := Parse("test", []byte(value))
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring(errSubstring))
			},
			Entry("invalid HTTP status code (too low)", `{
				"verify":{"method":"GET","uri":"/a","expected":{"x":1}},
				"errorDetection":{"httpStatusCodes":[200]},
				"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]
			}`, "not a valid error status code"),
			Entry("invalid HTTP status code (too high)", `{
				"verify":{"method":"GET","uri":"/a","expected":{"x":1}},
				"errorDetection":{"httpStatusCodes":[600]},
				"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]
			}`, "not a valid error status code"),
			Entry("empty bodyContains pattern", `{
				"verify":{"method":"GET","uri":"/a","expected":{"x":1}},
				"errorDetection":{"bodyContains":["valid", ""]},
				"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]
			}`, "empty patterns are not allowed"),
			Entry("whitespace-only bodyContains pattern", `{
				"verify":{"method":"GET","uri":"/a","expected":{"x":1}},
				"errorDetection":{"bodyContains":["   "]},
				"steps":[{"when":"NotFound","method":"POST","uri":"/c","body":{"x":1}},{"when":"Different","method":"PATCH","uri":"/a","body":{"x":1}}]
			}`, "empty patterns are not allowed"),
		)
	})
})
