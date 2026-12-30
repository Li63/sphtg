package selfmedia

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// unknownReadOnlyPyBrowserClient is intentionally narrower than the normal
// publisher client. Reconciliation code cannot publish, edit, save a draft, or
// retry a submission through this interface.
type unknownReadOnlyPyBrowserClient interface {
	GetJSON(context.Context, string) (json.RawMessage, error)
	VerifyUnknown(context.Context, pybrowser.VerifyUnknownRequestDTO) (pybrowser.VerifyUnknownResultDTO, error)
}

// unknownVerificationSubstageError carries only a fixed read-only list stage.
type unknownVerificationSubstageError struct {
	cause            error
	substage         string
	pagesScanned     int
	rowCountObserved int
	rowCountExpected int
}

func (e *unknownVerificationSubstageError) Error() string { return e.cause.Error() }
func (e *unknownVerificationSubstageError) Unwrap() error { return e.cause }

// PyBrowserUnknownReadOnlyVerifier adapts the deliberately read-only
// geo-pybrowser endpoint to the self-media unknown-outcome reconciler.
type PyBrowserUnknownReadOnlyVerifier struct {
	client    unknownReadOnlyPyBrowserClient
	supported map[string]struct{}
}

// pyBrowserUnknownReadOnlyPlatforms is the server-side advertisement for
// platform-specific adapters that have completed the read-only reconciliation
// acceptance process. It is deliberately empty while geo-pybrowser's
// READ_ONLY_UNKNOWN_VERIFIERS registry is empty. A normal publisher being
// available is not evidence that management-list pagination, account identity,
// and publication timestamps are safe to use for unknown reconciliation.
var pyBrowserUnknownReadOnlyPlatforms = []string{"toutiao"}

// NewPyBrowserUnknownReadOnlyVerifier constructs a fail-closed verifier. A nil
// client is allowed so application assembly can disable reconciliation without
// exposing any publishing/editor method to this component.
func NewPyBrowserUnknownReadOnlyVerifier(client unknownReadOnlyPyBrowserClient) *PyBrowserUnknownReadOnlyVerifier {
	return newPyBrowserUnknownReadOnlyVerifier(client, pyBrowserUnknownReadOnlyPlatforms)
}

func (v *PyBrowserUnknownReadOnlyVerifier) Supports(platformCode string) bool {
	if v == nil || v.client == nil {
		return false
	}
	_, ok := v.supported[normalizeUnknownPlatformCode(platformCode)]
	return ok
}

// Ready probes the authenticated read-only pool endpoint before reconciliation
// acquires an account browser lease. An empty pool is valid: slots are launched
// lazily, while available reports whether the browser driver initialized.
func (v *PyBrowserUnknownReadOnlyVerifier) Ready(ctx context.Context) bool {
	if v == nil || v.client == nil || ctx == nil || ctx.Err() != nil {
		return false
	}
	raw, err := v.client.GetJSON(ctx, "/v1/pool/stats")
	if err != nil {
		return false
	}
	var stats struct {
		Available bool `json:"available"`
	}
	return json.Unmarshal(raw, &stats) == nil && stats.Available
}

// newPyBrowserUnknownReadOnlyVerifier keeps support advertisement explicit and
// testable without making the production constructor infer support from the
// ordinary publisher registry. Unknown or duplicate codes are ignored, so a
// future adapter must be both a known self-media platform and deliberately
// listed above before the reconciler will call the transport.
func newPyBrowserUnknownReadOnlyVerifier(
	client unknownReadOnlyPyBrowserClient,
	platformCodes []string,
) *PyBrowserUnknownReadOnlyVerifier {
	supported := make(map[string]struct{}, len(platformCodes))
	for _, code := range platformCodes {
		code = normalizeUnknownPlatformCode(code)
		if IsKnownPlatform(code) {
			supported[code] = struct{}{}
		}
	}
	return &PyBrowserUnknownReadOnlyVerifier{client: client, supported: supported}
}

func (v *PyBrowserUnknownReadOnlyVerifier) VerifyUnknown(
	ctx context.Context,
	request UnknownReadOnlyVerificationRequest,
) (UnknownReadOnlyVerificationResult, error) {
	platformCode := normalizeUnknownPlatformCode(request.PlatformCode)
	if !v.Supports(platformCode) {
		return UnknownReadOnlyVerificationResult{}, ErrUnknownVerificationUnsupported
	}

	account := toAccountDTO(&request.Account)
	// Identity labels are not required to enumerate a management list. Keeping
	// them out prevents an adapter from echoing a request-provided login name as
	// supposedly independently observed account evidence.
	account.AccountName = ""
	account.LoginName = ""
	account.SensitiveConfig = nil
	// Management-list verification needs only the durable account id, platform,
	// and restored browser session. Historical ExtraConfig is intentionally not
	// forwarded: extension keys are open-ended and may contain platform UIDs or
	// author aliases that must be observed independently by the verifier.
	account.ExtraConfig = nil

	response, err := v.client.VerifyUnknown(ctx, pybrowser.VerifyUnknownRequestDTO{
		PlatformCode: platformCode,
		ProxyURL:     request.ProxyURL,
		Account:      account,
		Title:        request.Title,
		WindowStart:  request.WindowStart,
		WindowEnd:    request.WindowEnd,
		CheckpointAt: request.CheckpointAt,
	})
	if err != nil {
		if apiErr, ok := pybrowser.AsAPIError(err); ok {
			if apiErr.TransportAmbiguous {
				return UnknownReadOnlyVerificationResult{}, fmt.Errorf("%w: %v", ErrUnknownVerificationSessionUncertain, err)
			}
			if apiErr.Code == pybrowser.CodeUnsupported {
				return UnknownReadOnlyVerificationResult{}, ErrUnknownVerificationUnsupported
			}
		}
		if apiErr, ok := pybrowser.AsAPIError(err); ok && response.Supported &&
			response.ErrorCode != "" && apiErr.Code == response.ErrorCode {
			if substage := boundedUnknownVerificationSubstage(response.FailureSubstage); substage != "" {
				return UnknownReadOnlyVerificationResult{}, &unknownVerificationSubstageError{cause: err, substage: substage, pagesScanned: boundedUnknownPagesScanned(response.PagesScanned), rowCountObserved: boundedUnknownRowCount(response.RowCountObserved, 11), rowCountExpected: boundedUnknownRowCount(response.RowCountExpected, 10)}
			}
		}
		return UnknownReadOnlyVerificationResult{}, err
	}
	if !response.Supported || response.ErrorCode == pybrowser.CodeUnsupported {
		return UnknownReadOnlyVerificationResult{}, ErrUnknownVerificationUnsupported
	}
	if response.ErrorCode != "" {
		cause := &pybrowser.APIError{Code: response.ErrorCode, Message: response.ErrorDetail}
		if substage := boundedUnknownVerificationSubstage(response.FailureSubstage); substage != "" {
			return UnknownReadOnlyVerificationResult{}, &unknownVerificationSubstageError{cause: cause, substage: substage, pagesScanned: boundedUnknownPagesScanned(response.PagesScanned), rowCountObserved: boundedUnknownRowCount(response.RowCountObserved, 11), rowCountExpected: boundedUnknownRowCount(response.RowCountExpected, 10)}
		}
		return UnknownReadOnlyVerificationResult{}, cause
	}

	result := UnknownReadOnlyVerificationResult{
		Complete:               response.Complete,
		ListingExhaustive:      response.ListingExhaustive,
		CurrentAccountVerified: response.CurrentAccountVerified,
		CoveredStart:           response.CoveredStart,
		CoveredEnd:             response.CoveredEnd,
		PagesScanned:           response.PagesScanned,
		Candidates:             make([]UnknownReadOnlyCandidate, 0, len(response.Candidates)),
	}
	for _, candidate := range response.Candidates {
		result.Candidates = append(result.Candidates, UnknownReadOnlyCandidate{
			PlatformCode:        candidate.PlatformCode,
			AccountID:           candidate.AccountID,
			AccountSubjectHash:  candidate.AccountSubjectHash,
			Title:               candidate.Title,
			PlatformPostID:      candidate.PlatformPostID,
			PublishedURL:        candidate.PublishedURL,
			PlatformPublishedAt: candidate.PlatformPublishedAt,
			ListingState:        candidate.ListingState,
		})
	}
	return result, nil
}

func normalizeUnknownPlatformCode(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

var _ UnknownReadOnlyVerifier = (*PyBrowserUnknownReadOnlyVerifier)(nil)

// Compile-time check that the production client satisfies the narrow transport.
var _ unknownReadOnlyPyBrowserClient = (*pybrowser.Client)(nil)
