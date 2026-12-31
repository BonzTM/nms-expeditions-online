package proxy

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	seasonPath = "/season"
	loginPath  = "/Steam"
)

// answer returns what the game receives. Every error is an *UpstreamError.
func (g *game) answer(ctx context.Context, host string, request *Request) (*Response, error) {
	switch path := request.path(); {
	case host == core.HostStatic && path == seasonPath:
		return g.answerSeason(ctx, request), nil
	case host == core.HostAuth && path == loginPath:
		return g.answerLogin(ctx, request)
	}
	return g.upstream.exchange(ctx, host, request, g.upstream.Timeouts.Total)
}

// answerSeason answers with the expedition. The real server only adds its headers, so it
// may fail.
func (g *game) answerSeason(ctx context.Context, request *Request) *Response {
	response, err := g.upstream.exchange(ctx, core.HostStatic, request, g.upstream.Timeouts.Season)
	if err != nil {
		log(ctx, g.console, fmt.Sprintf("[WARN] %s: the real server failed: %s. The proxy answers alone.", seasonPath, failureReason(err)))
		response = &Response{}
	}
	response.replaceBody(request.Method, g.expedition.Body)
	log(ctx, g.console, fmt.Sprintf("[INTERCEPTED] %s: the custom expedition with SeasonId %s", seasonPath, g.expedition.SeasonID))
	return response
}

// answerLogin answers with the patched login, or with the original one and a warning.
func (g *game) answerLogin(ctx context.Context, request *Request) (*Response, error) {
	response, err := g.upstream.exchange(ctx, core.HostAuth, request, g.upstream.Timeouts.Total)
	if err != nil || request.Method == http.MethodHead {
		return response, err
	}
	patched, err := g.patchLogin(response)
	if err != nil {
		log(ctx, g.console, fmt.Sprintf("[WARN] The login answer (status %d) is not changed: %v", response.StatusCode, err))
		return response, nil
	}
	response.replaceBody(request.Method, patched)
	log(ctx, g.console, fmt.Sprintf("[INTERCEPTED] %s: the season is now %s", loginPath, g.expedition.SeasonID))
	return response, nil
}

func (g *game) patchLogin(response *Response) ([]byte, error) {
	encodings := response.head.values(contentEncoding)
	body, err := decodeContent(response.Body, strings.Join(encodings, ","))
	if err != nil {
		return nil, err
	}
	return core.PatchSeasonData(body, g.expedition)
}

func (r *Request) path() string {
	path, _, _ := strings.Cut(r.Target, "?")
	return path
}

// replaceBody turns the answer into a success with this JSON text. Header lines that do
// not describe the old body stay as they are.
func (r *Response) replaceBody(method string, body []byte) {
	h := head{start: "HTTP/1.1 200 OK", fields: r.head.fields}
	h.remove(contentEncoding)
	h.remove(transferEncoding)
	h.remove(contentLength)
	if len(h.values(contentType)) == 0 {
		h.fields = append([]field{newField("Content-Type", "application/json; charset=utf-8")}, h.fields...)
	}
	h.fields = append(h.fields, newField("Content-Length", strconv.Itoa(len(body))))
	*r = Response{StatusCode: http.StatusOK, Body: body, Close: h.asksForClose(), head: h}
	if method == http.MethodHead {
		r.Body = nil
	}
}
