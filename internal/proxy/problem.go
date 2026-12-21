package proxy

import (
	"encoding/json"
	"net/http"
)

const (
	// ProblemContentType is the RFC 7807 media type.
	ProblemContentType = "application/problem+json"

	problemTypeRateLimited        = "https://api-gateway.local/problems/rate-limit-exceeded"
	problemTypeBadGateway         = "https://api-gateway.local/problems/bad-gateway"
	problemTypeServiceUnavailable = "https://api-gateway.local/problems/service-unavailable"
)

// Problem is an RFC 7807 problem details response.
type Problem struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance,omitempty"`
}

// WriteProblem writes an RFC 7807 error response with the problem+json media type.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, problemType, title, detail string) {
	problem := Problem{
		Type:   problemType,
		Title:  title,
		Status: status,
		Detail: detail,
	}
	if r != nil && r.URL != nil {
		problem.Instance = r.URL.Path
	}

	w.Header().Set("Content-Type", ProblemContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem)
}
