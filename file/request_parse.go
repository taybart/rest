package file

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/taybart/rest/request"
	"github.com/zclconf/go-cty/cty"
)

type HCLRequest struct {
	shouldSkip bool
	Label      string   `hcl:"label,label"`
	Body       hcl.Body `hcl:",remain"`
	BlockIndex int
}

func (p *Parser) Request(hreq *HCLRequest) (request.Request, error) {
	req, err := p.request(hreq)
	if err != nil {
		return req, err
	}
	if p.Config.DefaultContentType && json.Valid([]byte(req.Body)) && !hasContentTypeHeader(req.Headers) {
		if req.Headers == nil {
			req.Headers = make(map[string]string)
		}
		req.Headers["Content-Type"] = "application/json"
	}
	return req, nil
}

func (p *Parser) request(hreq *HCLRequest) (request.Request, error) {
	if hreq == nil {
		return request.Request{}, fmt.Errorf("request not found")
	}

	req := request.Request{Label: hreq.Label, Block: &hreq.Body}
	if err := p.decode(hreq.Body, &req); err != nil {
		return req, fmt.Errorf("error decoding request hreq(%s)", hreq.Label)
	}
	if hreq.shouldSkip {
		req.Skip = true
	}
	lang, err := p.scriptLang(req.AfterHCL)
	if err != nil {
		return req, err
	}
	req.Lang = lang

	after, err := p.marshalAfter(req.AfterHCL)
	if err != nil {
		return req, err
	}
	req.After = after

	if req.CopyFrom != "" {
		var copyFromBody *HCLRequest
		for _, h := range p.Root.Requests {
			if h.Label == req.CopyFrom {
				copyFromBody = h
			}
		}
		if copyFromBody == nil {
			return req, fmt.Errorf("request (%s) copy_from not found: %s", hreq.Label, req.CopyFrom)
		}
		copyFrom, err := p.request(copyFromBody)
		if err != nil {
			return req, err
		}
		req.CombineFrom(copyFrom)
	}

	body, err := p.marshalRequestBody(req.BodyHCL, req.Headers)
	if err != nil {
		return req, err
	}
	if body != "" {
		req.Body = body
	}
	if req.Expect != nil {
		req.Expect.Body, err = p.marshalBody(req.Expect.BodyHCL)
		if err != nil {
			return req, err
		}
	}
	if err := req.SetDefaults(p.Ctx); err != nil {
		return req, err
	}
	req.Exports = p.RawExports
	// make body look nice if its json
	if json.Valid([]byte(req.Body)) {
		var buf bytes.Buffer
		err := json.Compact(&buf, []byte(req.Body))
		if err != nil {
			return req, err
		}
		req.Body = buf.String()
		// requests[label] = req
	}
	return req, nil
}

func (p *Parser) Requests() (map[string]request.Request, error) {
	requests := map[string]request.Request{}
	labels := []string{}

	for i, block := range p.Root.Requests {
		if slices.Contains(labels, block.Label) {
			return requests, fmt.Errorf(`labels must be unique: "%s" already exists`, block.Label)
		}

		// TODO: this needs a lot of information, maybe its best to break
		// up parsing and pass back the parser to the rest object
		req, err := p.Request(block)
		if err != nil {
			return requests, err
		}
		// req.BlockIndex = i
		p.Root.Requests[i].BlockIndex = i

		requests[req.Label] = req
		labels = append(labels, req.Label)
	}
	// process copy_froms
	for label, req := range requests {
		if requests[label].CopyFrom != "" {
			if _, ok := requests[req.CopyFrom]; !ok {
				return requests, fmt.Errorf("request (%s) copy_from not found: %s", label, req.CopyFrom)
			}
			req.CombineFrom(requests[req.CopyFrom])
			requests[label] = req
		}
		// check that required fields are set
		if requests[label].URL == "" {
			return requests, fmt.Errorf("url is required for request: %s", req.Label)
		}
	}
	return requests, nil
}

func hasContentTypeHeader(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "Content-Type") {
			return true
		}
	}
	return false
}

func isFormContentType(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			ct := strings.ToLower(strings.TrimSpace(v))
			if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				return true
			}
		}
	}
	return false
}

func (p *Parser) marshalRequestBody(bodyHCL hcl.Expression, headers map[string]string) (string, error) {
	if isFormContentType(headers) {
		bodyVal, diags := bodyHCL.Value(p.Ctx)
		if diags.HasErrors() {
			p.writeDiags(diags)
			return "", errors.New("could not decode body")
		}
		if bodyVal.Type().IsMapType() || bodyVal.Type().IsObjectType() {
			return encodeFormValue(bodyVal)
		}
	}
	return p.marshalBody(bodyHCL)
}

func (p *Parser) marshalAfter(afterHCL hcl.Expression) (string, error) {
	if afterHCL == nil {
		return "", nil
	}
	afterVal, diags := afterHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return "", errors.New("could not decode after")
	}
	afterVal, _ = afterVal.Unmark()
	if afterVal.IsNull() {
		return "", nil
	}
	if afterVal.Type() == cty.String {
		return afterVal.AsString(), nil
	}
	if afterVal.Type().IsTupleType() || afterVal.Type().IsListType() {
		var parts []string
		it := afterVal.ElementIterator()
		for it.Next() {
			_, elem := it.Element()
			elem, _ = elem.Unmark()
			if elem.IsNull() {
				continue
			}
			if elem.Type() != cty.String {
				return "", fmt.Errorf("after list elements must be strings, got %s", elem.Type().FriendlyName())
			}
			parts = append(parts, elem.AsString())
		}
		return strings.Join(parts, "\n"), nil
	}
	return "", fmt.Errorf("after must be a string or list of strings, got %s", afterVal.Type().FriendlyName())
}
