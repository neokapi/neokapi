// Package stripetest is a server that answers the part of Stripe's API that
// Bowrain uses, for tests. It has the objects of one Stripe account in memory:
// a request changes them, and a later request reads the change.
//
// A test creates objects with Create, reads them with Get, and reads what
// Bowrain sent with Requests. A field in an answer has the shape of Stripe's API
// reference, but only the fields Bowrain reads are there.
package stripetest

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Object is one object of the API, as its JSON.
type Object = map[string]any

// Request is a request the server received, with its form decoded: the field
// a[b][0] is Form["a"].(Object)["b"].([]any)[0].
type Request struct {
	Method string
	Path   string
	Form   Object
}

// Server is a Stripe account in memory.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	next     int
	kinds    map[string][]string // the ids of a kind, from the oldest
	objects  map[string]Object
	requests []Request
	failures map[string]Failure
	now      func() time.Time
	vat      int64
}

// Failure is an answer that Stripe gives instead of the requested change.
type Failure struct {
	Status  int
	Type    string
	Code    string
	Message string
	Param   string
	// Decline is the decline_code of a card error.
	Decline string
}

// New starts a server for an empty account. The caller closes it.
func New() *Server {
	s := &Server{
		kinds:    map[string][]string{},
		objects:  map[string]Object{},
		failures: map[string]Failure{},
		now:      time.Now,
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// SetClock sets the time of the account.
func (s *Server) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// CountFrom sets the number of the next id. Two accounts in one test count from different
// numbers, because no two accounts of Stripe have an object with the same id.
func (s *Server) CountFrom(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = n
}

// prefixes has the start of an id for each kind of object.
var prefixes = map[string]string{
	"customers":                     "cus_",
	"products":                      "prod_",
	"prices":                        "price_",
	"subscriptions":                 "sub_",
	"invoices":                      "in_",
	"checkout/sessions":             "cs_",
	"billing_portal/sessions":       "bps_",
	"billing_portal/configurations": "bpc_",
	"billing/meters":                "mtr_",
	"webhook_endpoints":             "we_",
	"payment_methods":               "pm_",
	"payment_intents":               "pi_",
	"setup_intents":                 "seti_",
	"subscription_schedules":        "sub_sched_",
}

// Create adds an object of a kind, such as "subscriptions", and returns its id.
func (s *Server) Create(kind string, o Object) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.create(kind, o)["id"].(string)
}

func (s *Server) create(kind string, o Object) Object {
	o = clone(o)
	s.next++
	if _, ok := o["id"]; !ok {
		o["id"] = fmt.Sprintf("%stest%d", prefixes[kind], s.next)
	}
	if _, ok := o["created"]; !ok {
		o["created"] = s.now().Unix() + int64(s.next)
	}
	if _, ok := o["metadata"]; !ok {
		o["metadata"] = Object{}
	}
	id := o["id"].(string)
	s.objects[id] = o
	s.kinds[kind] = append(s.kinds[kind], id)
	return o
}

// Update sets fields of an object.
func (s *Server) Update(id string, fields Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.objects[id], clone(fields))
}

// Delete removes an object, so that Stripe does not have it.
func (s *Server) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, id)
}

// Get returns a copy of an object, or nil.
func (s *Server) Get(id string) Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.objects[id]; ok {
		return clone(o)
	}
	return nil
}

// All returns the objects of a kind, from the oldest.
func (s *Server) All(kind string) []Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Object
	for _, id := range s.kinds[kind] {
		if o, ok := s.objects[id]; ok {
			out = append(out, clone(o))
		}
	}
	return out
}

// Fail makes every request with this method and path fail, such as
// "POST /v1/customers". A failure without a status ends it.
func (s *Server) Fail(request string, f Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Status == 0 {
		delete(s.failures, request)
		return
	}
	s.failures[request] = f
}

// Requests returns the requests received that change something, from the first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Subscription returns the JSON of a subscription with one item.
func Subscription(customerID, workspaceID, priceID, plan string, quantity int, status string) Object {
	start := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	return Object{
		"object":   "subscription",
		"customer": customerID,
		"status":   status,
		"metadata": Object{"workspace_id": workspaceID},
		"items": Object{"object": "list", "data": []any{Object{
			"id":                   "si_" + priceID,
			"object":               "subscription_item",
			"quantity":             quantity,
			"price":                Object{"id": priceID, "object": "price", "metadata": Object{"bowrain_plan": plan}},
			"current_period_start": start.Unix(),
			"current_period_end":   start.AddDate(0, 1, 0).Unix(),
		}}},
	}
}

// Event returns a webhook payload for an object and its signature.
func Event(secret, id, eventType string, object Object) (payload []byte, signature string) {
	payload, err := json.Marshal(Object{
		"id":          id,
		"object":      "event",
		"type":        eventType,
		"api_version": stripe.APIVersion,
		"created":     time.Now().Unix(),
		"data":        Object{"object": answered(object)},
	})
	if err != nil {
		panic(err)
	}
	return payload, Sign(secret, payload)
}

// Sign returns the Stripe-Signature header of a payload.
func Sign(secret string, payload []byte) string {
	now := time.Now()
	return fmt.Sprintf("t=%d,v1=%s", now.Unix(), hex.EncodeToString(stripe.ComputeSignature(now, payload, secret)))
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := r.ParseForm(); err != nil {
		writeFailure(w, Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Message: err.Error()})
		return
	}
	form := decode(r.Form)
	if r.Method != http.MethodGet {
		s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Form: form})
	}
	if f, ok := s.failures[r.Method+" "+r.URL.Path]; ok {
		writeFailure(w, f)
		return
	}
	answer, failure := s.answer(r.Method, strings.TrimPrefix(r.URL.Path, "/v1/"), form)
	if failure != nil {
		writeFailure(w, *failure)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	answer = answered(s.expanded(answer, form))
	if !strings.Contains(r.Form.Encode(), "subscription_update.products") {
		answer = clone(answer)
		withoutPortalProducts(answer)
	}
	_ = json.NewEncoder(w).Encode(answer)
}

// withoutPortalProducts removes the products of a portal configuration, which
// Stripe returns only when the request expands them.
func withoutPortalProducts(o Object) {
	if data, ok := o["data"].([]any); ok {
		for _, item := range data {
			if o, ok := item.(Object); ok {
				withoutPortalProducts(o)
			}
		}
	}
	if features, ok := o["features"].(Object); ok {
		if update, ok := features["subscription_update"].(Object); ok {
			delete(update, "products")
		}
	}
}

// requestOnly has the fields that Stripe takes in a request and leaves out of
// the object it returns. Get and All return them.
var requestOnly = []string{"line_items", "subscription_data", "flow_data"}

func answered(o Object) Object {
	out := maps.Clone(o)
	for _, field := range requestOnly {
		delete(out, field)
	}
	if out["object"] == "invoice" && out["lines"] != nil {
		out["lines"] = linesOf(o, Object{})
	}
	if data, ok := out["data"].([]any); ok {
		list := make([]any, len(data))
		for i, item := range data {
			list[i] = item
			if o, ok := item.(Object); ok {
				list[i] = answered(o)
			}
		}
		out["data"] = list
	}
	return out
}

// missing is the answer for an id that no object of the kind has. kind is the
// collection in the address, such as "subscriptions".
func missing(kind, id string) *Failure {
	what := strings.TrimSuffix(kind[strings.LastIndex(kind, "/")+1:], "s")
	switch kind {
	case "checkout/sessions":
		return &Failure{Status: http.StatusNotFound, Type: "invalid_request_error", Code: "resource_missing", Message: "No such checkout.session: " + id}
	case "payment_methods":
		what = "PaymentMethod"
	case "setup_intents":
		what = "setupintent"
	case "subscription_schedules":
		what = "subscription schedule"
	}
	return &Failure{Status: http.StatusNotFound, Type: "invalid_request_error", Code: "resource_missing", Message: "No such " + what + ": '" + id + "'"}
}

func invalid(message string) *Failure {
	return &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Message: message}
}

// answer runs one request.
func (s *Server) answer(method, path string, form Object) (Object, *Failure) {
	switch {
	case method == http.MethodPost && path == "invoices/create_preview":
		return s.preview(form)
	case method == http.MethodPost && path == "subscription_schedules":
		return s.createSchedule(form)
	case prefixes[path] != "" && method == http.MethodGet:
		return s.list(path, form)
	case prefixes[path] != "":
		return s.post(path, form)
	}
	cut := strings.LastIndex(path, "/")
	if cut < 0 {
		return nil, invalid("unknown path " + path)
	}
	kind, id, action := path[:cut], path[cut+1:], ""
	if prefixes[kind] == "" {
		action = id
		cut = strings.LastIndex(kind, "/")
		if cut < 0 {
			return nil, invalid("unknown path " + path)
		}
		kind, id = kind[:cut], kind[cut+1:]
	}
	if prefixes[kind] == "" {
		return nil, invalid("unknown path " + path)
	}
	o, ok := s.objects[id]
	if !ok {
		return nil, missing(kind, id)
	}
	switch {
	case method == http.MethodGet && action == "":
		return o, nil
	case method == http.MethodGet && kind == "invoices" && action == "lines":
		return linesOf(o, form), nil
	case method == http.MethodPost && action != "":
		return s.act(kind, action, o)
	case method == http.MethodDelete && kind == "subscriptions":
		o["status"], o["schedule"], o["pending_update"] = "canceled", nil, nil
		return o, nil
	case method == http.MethodPost && kind == "subscriptions":
		return s.changeSubscription(o, form)
	case method == http.MethodPost && kind == "subscription_schedules":
		return s.changeSchedule(o, form)
	case method == http.MethodPost:
		delete(form, "expand")
		merge(o, form)
		return o, nil
	}
	return nil, invalid(method + " " + path + " has no answer here")
}

// list answers a list request. A filter is a field of the objects.
func (s *Server) list(kind string, form Object) (Object, *Failure) {
	if customer, ok := form["customer"].(string); ok && s.objects[customer] == nil {
		return nil, &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "resource_missing", Param: "customer", Message: "No such customer: '" + customer + "'"}
	}
	limit := 10
	if n, ok := form["limit"].(int64); ok {
		limit = int(n)
	}
	data := []any{}
	more := false
	for _, id := range slices.Backward(s.kinds[kind]) {
		o := s.objects[id]
		if o == nil || !matches(kind, o, form) {
			continue
		}
		if len(data) == limit {
			more = true
			break
		}
		data = append(data, o)
	}
	return Object{"object": "list", "data": data, "has_more": more, "url": "/v1/" + kind}, nil
}

// linesOf returns a page of the lines of an invoice. With the invoice itself, Stripe
// returns the first 10.
func linesOf(inv, form Object) Object {
	var all []any
	if lines, ok := inv["lines"].(Object); ok {
		all, _ = lines["data"].([]any)
	}
	limit := 10
	if n, ok := form["limit"].(int64); ok {
		limit = int(n)
	}
	page, more := []any{}, false
	after := str(form["starting_after"])
	for i, item := range all {
		id := fmt.Sprintf("il_%s_%d", inv["id"], i)
		switch {
		case after != "":
			if id == after {
				after = ""
			}
			continue
		case len(page) == limit:
			more = true
		default:
			line := maps.Clone(item.(Object))
			line["id"] = id
			page = append(page, line)
		}
	}
	return Object{"object": "list", "data": page, "has_more": more, "url": fmt.Sprintf("/v1/invoices/%s/lines", inv["id"])}
}

func matches(kind string, o, form Object) bool {
	if keys, ok := form["lookup_keys"].([]any); ok && !slices.Contains(keys, o["lookup_key"]) {
		return false
	}
	// Without a status Stripe leaves out the canceled subscriptions.
	if kind == "subscriptions" && form["status"] == nil && o["status"] == "canceled" {
		return false
	}
	for _, field := range []string{"customer", "status", "active", "is_default"} {
		if want, ok := form[field]; ok && want != "all" && o[field] != want {
			return false
		}
	}
	return true
}

// post answers a request that creates an object.
func (s *Server) post(kind string, form Object) (Object, *Failure) {
	if customer, ok := form["customer"].(string); ok && s.objects[customer] == nil {
		return nil, &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "resource_missing", Param: "customer", Message: "No such customer: '" + customer + "'"}
	}
	o := clone(form)
	switch kind {
	case "prices", "products", "billing_portal/configurations":
		o["active"] = true
	case "billing/meters":
		o["status"] = "active"
	case "webhook_endpoints":
		o["secret"] = "whsec_created"
	case "checkout/sessions":
		if f := s.checkSession(form); f != nil {
			return nil, f
		}
		o["status"] = "open"
		o["payment_status"] = "unpaid"
		o["object"] = "checkout.session"
		o = s.create(kind, o)
		if form["ui_mode"] == "embedded_page" {
			o["client_secret"] = o["id"].(string) + "_secret_test"
		} else {
			o["url"] = "https://checkout.stripe.com/c/pay/" + o["id"].(string)
		}
		return o, nil
	case "billing_portal/sessions":
		if f := s.checkPortalFlow(form); f != nil {
			return nil, f
		}
		o = s.create(kind, o)
		o["url"] = "https://billing.stripe.com/p/session/" + o["id"].(string)
		return o, nil
	}
	return s.create(kind, o), nil
}

// checkPortalFlow rejects the plan change that Stripe's portal rejects.
func (s *Server) checkPortalFlow(form Object) *Failure {
	flow, _ := form["flow_data"].(Object)
	if flow == nil || flow["type"] != "subscription_update_confirm" {
		return nil
	}
	confirm := flow["subscription_update_confirm"].(Object)
	sub := s.objects[confirm["subscription"].(string)]
	if sub == nil {
		return missing("subscriptions", confirm["subscription"].(string))
	}
	want := confirm["items"].([]any)[0].(Object)
	have := sub["items"].(Object)["data"].([]any)[0].(Object)
	if want["id"] != have["id"] {
		return invalid("the subscription has no item " + fmt.Sprint(want["id"]))
	}
	if want["price"] == have["price"].(Object)["id"] && fmt.Sprint(want["quantity"]) == fmt.Sprint(have["quantity"]) {
		return invalid("The subscription is already on this price and quantity.")
	}
	return nil
}

func writeFailure(w http.ResponseWriter, f Failure) {
	e := Object{"type": f.Type, "message": f.Message}
	if f.Code != "" {
		e["code"] = f.Code
	}
	if f.Param != "" {
		e["param"] = f.Param
	}
	if f.Decline != "" {
		e["decline_code"] = f.Decline
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.Status)
	_ = json.NewEncoder(w).Encode(Object{"error": e})
}

// clone copies an object through JSON, with whole numbers as int64.
func clone(o Object) Object {
	raw, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		panic(err)
	}
	return numbers(out).(Object)
}

func numbers(v any) any {
	switch v := v.(type) {
	case Object:
		for k := range v {
			v[k] = numbers(v[k])
		}
	case []any:
		for i := range v {
			v[i] = numbers(v[i])
		}
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		f, _ := v.Float64()
		return f
	}
	return v
}

// merge sets the fields of a form on an object. A form with a list replaces it.
func merge(o, form Object) {
	for k, v := range form {
		from, ok := v.(Object)
		into, had := o[k].(Object)
		if ok && had {
			merge(into, from)
			continue
		}
		o[k] = v
	}
}

// decode turns form fields like a[b][0][c]=1 into nested objects and lists.
func decode(form url.Values) Object {
	root := Object{}
	for key, values := range form {
		if len(values) == 0 {
			continue
		}
		path := strings.FieldsFunc(key, func(r rune) bool { return r == '[' || r == ']' })
		at := root
		for _, p := range path[:len(path)-1] {
			child, ok := at[p].(Object)
			if !ok {
				child = Object{}
				at[p] = child
			}
			at = child
		}
		last := path[len(path)-1]
		if strings.HasSuffix(key, "[]") {
			list := make([]any, len(values))
			for i, v := range values {
				list[i] = v
			}
			at[last] = list
			continue
		}
		// These are text also when they are written with digits.
		if last == "name" || len(path) > 1 && path[len(path)-2] == "metadata" {
			at[last] = values[0]
			continue
		}
		at[last] = scalar(values[0])
	}
	return lists(root).(Object)
}

func scalar(v string) any {
	switch v {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n
	}
	return v
}

// lists turns an object whose keys are 0, 1, 2 into a list.
func lists(v any) any {
	o, ok := v.(Object)
	if !ok {
		return v
	}
	for k := range o {
		o[k] = lists(o[k])
	}
	if len(o) == 0 {
		return o
	}
	list := make([]any, len(o))
	for k, item := range o {
		i, err := strconv.Atoi(k)
		if err != nil || i < 0 || i >= len(o) {
			return o
		}
		list[i] = item
	}
	return list
}
