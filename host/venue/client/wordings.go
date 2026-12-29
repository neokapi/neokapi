package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/neokapi/neokapi/core/venue"
)

// maxPendingWordings is how often NeverHad asks again while the venue reads its
// translations. The venue holds each question for most of a minute.
const maxPendingWordings = 5

// NeverHad reports, for each of asked, whether the venue never had that wording
// as a translation into language. known is false for a server that cannot say,
// such as one from before the route.
func (c *Client) NeverHad(ctx context.Context, language string, asked []venue.AskedWording) (never []bool, known bool, err error) {
	return c.neverHadIn(ctx, wordingsQuestion{Language: language}, asked)
}

// NeverHadHere is NeverHad for each text by itself, on the stream alone: a
// wording that another text has, or another stream, is new to it. known is false
// for a server without this request.
func (c *Client) NeverHadHere(ctx context.Context, language string, asked []venue.AskedWording) (never []bool, known bool, err error) {
	return c.neverHadIn(ctx, wordingsQuestion{Language: language, Here: true}, asked)
}

// errAnsweredForProject is for a response that covers the whole project where the
// request was for each text by itself, from a server without that request.
var errAnsweredForProject = errors.New("the server answered for the whole project")

// wordingsQuestion is the body of the request.
type wordingsQuestion struct {
	Language string               `json:"language"`
	Here     bool                 `json:"here,omitempty"`
	Wordings []venue.AskedWording `json:"wordings"`
}

func (c *Client) neverHadIn(ctx context.Context, q wordingsQuestion, asked []venue.AskedWording) (never []bool, known bool, err error) {
	if c == nil {
		return nil, false, errNotConnected()
	}
	never = make([]bool, len(asked))
	for from := 0; from < len(asked); from += venue.MaxAskedWordings {
		to := min(from+venue.MaxAskedWordings, len(asked))
		q.Wordings = asked[from:to]
		at, err := c.neverHad(ctx, q)
		for range maxPendingWordings {
			if se, ok := errors.AsType[*StatusError](err); !ok || se.Code != venue.CodeWordingsPending {
				break
			}
			at, err = c.neverHad(ctx, q)
		}
		if errors.Is(err, errAnsweredForProject) {
			return nil, false, nil
		}
		if se, ok := errors.AsType[*StatusError](err); ok {
			switch se.StatusCode {
			case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
				return nil, false, nil
			}
		}
		if err != nil {
			return nil, false, err
		}
		for _, i := range at {
			if i < 0 || i >= to-from {
				return nil, false, fmt.Errorf("the response has a wording that was not in the request (%d of %d)", i, to-from)
			}
			never[from+i] = true
		}
	}
	return never, true, nil
}

func (c *Client) neverHad(ctx context.Context, q wordingsQuestion) ([]int, error) {
	body, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.streamPrefix()+"/wordings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// A read, by POST for its size.
	resp, err := c.Do(sameEffect(req))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, NewStatusError("wordings", resp.StatusCode, b)
	}
	var answer struct {
		Never []int `json:"never"`
		Here  bool  `json:"here"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("decode the answer about wordings: %w", err)
	}
	if q.Here && !answer.Here {
		return nil, errAnsweredForProject
	}
	return answer.Never, nil
}
