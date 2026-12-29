package httpx

import (
	"mime"
	"net/http"
	"strings"
)

// CSRFHeader must be "1" on every unsafe request. A cross-site form or img cannot set custom
// headers, and a cross-origin fetch that sets it triggers a CORS preflight we never answer.
const CSRFHeader = "X-Lifeholder-CSRF"

// RPCPathPrefix starts every Connect procedure path ("/lifeholder.tasks.v1.TasksService/ListTasks").
const RPCPathPrefix = "/lifeholder."

// CSRF protects unsafe methods (§9.4) for an app served at publicOrigin alone: CSRFFor with
// NewOrigins(publicOrigin).
func CSRF(publicOrigin string, multipartPrefixes ...string) Middleware {
	return CSRFFor(NewOrigins(publicOrigin), multipartPrefixes...)
}

// CSRFFor protects unsafe methods (§9.4). Every app on the same registrable domain is "same site"
// for SameSite cookies, so the cookie attribute alone does not stop a sibling app (another
// self-hosted service under the same parent domain) from posting here. Requests must carry
// CSRFHeader, come from one of origins (Origin header, or Sec-Fetch-Site: same-origin when a
// browser omits Origin), and send JSON — or multipart only under multipartPrefixes, or a Connect,
// gRPC or gRPC-Web body only under RPCPathPrefix.
func CSRFFor(origins Origins, multipartPrefixes ...string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			if r.Header.Get(CSRFHeader) != "1" {
				WriteProblem(w, r, http.StatusForbidden, "csrf", "missing "+CSRFHeader+" header")
				return
			}
			origin := r.Header.Get("Origin")
			switch {
			case origin != "":
				if !origins.Allows(origin) {
					WriteProblem(w, r, http.StatusForbidden, "csrf", "cross-origin request")
					return
				}
			case r.Header.Get("Sec-Fetch-Site") != "same-origin":
				WriteProblem(w, r, http.StatusForbidden, "csrf", "request origin unknown")
				return
			}
			if !allowedBody(r, multipartPrefixes) {
				WriteProblem(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "send application/json")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func allowedBody(r *http.Request, multipartPrefixes []string) bool {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		// Bodiless POST/DELETE (approve, delete by id).
		return r.ContentLength == 0
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	switch mt {
	case "application/json":
		return true
	case "application/proto", "application/connect+json", "application/connect+proto",
		"application/grpc", "application/grpc+proto", "application/grpc+json",
		"application/grpc-web", "application/grpc-web+proto", "application/grpc-web+json":
		// Connect unary JSON is application/json above; these are its binary and streaming forms.
		// A cross-site form cannot send any of them, and the header and origin checks still apply.
		return strings.HasPrefix(r.URL.Path, RPCPathPrefix)
	case "multipart/form-data":
		for _, p := range multipartPrefixes {
			if strings.HasPrefix(r.URL.Path, p) {
				return true
			}
		}
	}
	return false
}
