package aiprovider

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
)

// promptCacheOffKey marks a request that is not to be cached.
type promptCacheOffKey struct{}

// WithoutPromptCache marks the calls made with this context as requests that no
// later request repeats. Some providers store the beginning of every long request
// and bill the stored tokens above the price of plain input, which pays off only
// when another request begins the same way within minutes. A provider that has a
// switch for this turns it off for these calls. The others ignore the mark.
func WithoutPromptCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, promptCacheOffKey{}, true)
}

// PromptCacheOff reports whether ctx has the mark of WithoutPromptCache, for a
// provider outside this package.
func PromptCacheOff(ctx context.Context) bool {
	off, _ := ctx.Value(promptCacheOffKey{}).(bool)
	return off
}

// openaiPromptCacheOptions is how OpenAI caches a request. In the explicit mode it
// stores only the beginnings that the request marks, so a request without a mark
// is neither stored nor read from the cache.
type openaiPromptCacheOptions struct {
	Mode string `json:"mode"`
}

const openaiPromptCacheParam = "prompt_cache_options"

// openaiWithoutCacheSwitch has the models that rejected the options. OpenAI takes
// them from GPT-5.6 on. It is kept for the process, because a host can create a
// provider for each piece of work.
var openaiWithoutCacheSwitch sync.Map

// promptCacheOptions returns the options that keep a request out of the cache, or
// nil when the request does not carry them. Only OpenAI's own endpoint gets them.
func (p *openaiChat) promptCacheOptions(ctx context.Context) *openaiPromptCacheOptions {
	if !PromptCacheOff(ctx) || p.config.BaseURL != openaiBaseURL {
		return nil
	}
	if _, rejected := openaiWithoutCacheSwitch.Load(p.config.Model); rejected {
		return nil
	}
	return &openaiPromptCacheOptions{Mode: "explicit"}
}

// rejectsPromptCacheOptions reports whether the endpoint rejected the options that
// this request had. No later request for the model carries them.
func (p *openaiChat) rejectsPromptCacheOptions(apiErr *APIError, sent openaiRequest) bool {
	if sent.PromptCacheOptions == nil {
		return false
	}
	// An argument that the endpoint does not have can be in the message alone, with
	// no param.
	param, message := rejection([]byte(apiErr.Body))
	if !strings.Contains(param, openaiPromptCacheParam) && !strings.Contains(message, openaiPromptCacheParam) {
		return false
	}
	openaiWithoutCacheSwitch.Store(p.config.Model, true)
	return true
}

// rejection returns the parameter and the message of an error of the API. Each can
// be empty.
func rejection(respBody []byte) (param, message string) {
	var e struct {
		Error struct {
			Param   string `json:"param"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(respBody, &e) != nil {
		return "", ""
	}
	return e.Error.Param, e.Error.Message
}
