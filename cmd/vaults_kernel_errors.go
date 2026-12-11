package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
)

var kernelVaultErrorURL = regexp.MustCompile(`(?i)https?://\S+`)
var kernelVaultErrorCode = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)

// The SDK adds an Idempotency-Key to every non-GET request. Go's transport treats
// that header plus GetBody as permission to replay a request after some connection
// failures, independently of the SDK retry setting. Vault writes can have side
// effects and must never be replayed implicitly, so remove the transport's replay
// body factory. Keep the key on requests with bodies for server-side classification;
// bodyless writes must drop it because the header alone makes them replayable.
func vaultWriteRequestOptions() []option.RequestOption {
	return []option.RequestOption{
		option.WithMaxRetries(0),
		option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			req.GetBody = nil
			if req.Body == nil || req.Body == http.NoBody {
				req.Header.Del("Idempotency-Key")
				req.Header.Del("X-Idempotency-Key")
			}
			return next(req)
		}),
	}
}

type kernelVaultTransportError struct {
	message string
	cause   error
}

func (e kernelVaultTransportError) Error() string        { return e.message }
func (e kernelVaultTransportError) Is(target error) bool { return errors.Is(e.cause, target) }

func safeKernelAPIError(apiErr *kernel.Error, code, message string) error {
	if !kernelVaultErrorCode.MatchString(code) {
		code = ""
	}
	raw, err := json.Marshal(map[string]string{"code": code, "message": message})
	if err != nil {
		return fmt.Errorf("request failed (http %d)", apiErr.StatusCode)
	}
	var safe kernel.Error
	if err := json.Unmarshal(raw, &safe); err != nil {
		return fmt.Errorf("request failed (http %d)", apiErr.StatusCode)
	}
	safe.StatusCode = apiErr.StatusCode
	return util.CleanedUpSdkError{Err: &safe}
}

func vaultSpecProvider(spec json.Marshaler) string {
	raw, err := spec.MarshalJSON()
	if err != nil {
		return ""
	}
	var value struct {
		Provider string `json:"provider"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value.Provider
}

func vaultSpecHasSingleUseCard(spec json.Marshaler) bool {
	raw, err := spec.MarshalJSON()
	if err != nil {
		return false
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	_, present := value["single_use_card"]
	return present
}

func kernelVaultRetryGuidance(operation string) string {
	switch operation {
	case "create":
		return "retry create once with the identical key and identical spec; it retrieves the existing item if creation succeeded. do not use a new key to recover a lost create response"
	case "add_payment_method":
		return "re-get the wallet with payment_methods expanded before another call; each call creates a separate enrollment link, so never repeat automatically"
	case "remove_payment_method":
		return "re-get the wallet with payment_methods expanded; retry removal only when the same method remains removal_pending and remove_payment_method is freshly advertised. reconcile any unresolved purchase first"
	case "authorize", "confirm_transaction", "restart_verification":
		guidance := "re-get the item and inspect state/events; invoke " + operation + " once more only if freshly advertised in available_operations, never in an automatic loop. otherwise follow the current state. never replay merchant checkout"
		if operation == "restart_verification" {
			guidance += ". share any new spend_approval privately; obtain user approval each time and new cardholder spend consent"
		}
		return guidance
	default:
		return "inspect item state and events before taking further action; no automatic retries"
	}
}

// Preserve SDK classification with a sanitized copy; the root handler prints SDK bodies.
func kernelVaultRequestError(err error, operation string) error {
	guidance := kernelVaultRetryGuidance(operation)
	var apiErr *kernel.Error
	if !errors.As(err, &apiErr) {
		return kernelVaultTransportError{message: fmt.Sprintf("%s result unavailable; %s", operation, guidance), cause: err}
	}
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal([]byte(apiErr.RawJSON()), &body)
	detail := kernelVaultErrorURL.ReplaceAllString(body.Message, "[redacted url]")
	switch {
	case apiErr.StatusCode == 429:
		guidance = retryAfterWait(apiErr) + "; " + guidance
	case operation == "authorize" && (body.Code == "browser_unavailable" || body.Code == "browser_not_found"):
		guidance = "no payment request was made; fix --browser-id to name an active browser session created with --vault for this vault, then authorize again"
	case apiErr.StatusCode == 409 && operation == "authorize":
		guidance = "authorization may be in flight, unresolved or unavailable in this state; there are no authorize inputs to fix. " + guidance
	case apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 && apiErr.StatusCode != 408:
		if operation == "create" {
			guidance = "inspect current state and correct the reported inputs or access before another request; never replay merchant checkout"
		}
		guidance = "the request was rejected; fix the reported inputs or access. " + guidance
	}
	return safeKernelAPIError(apiErr, body.Code, fmt.Sprintf("%s failed (http %d): %s; %s", operation, apiErr.StatusCode, detail, guidance))
}

// retryAfterWait says how long to wait after a 429, using a valid Retry-After header when present.
func retryAfterWait(apiErr *kernel.Error) string {
	if apiErr.Response != nil {
		after := apiErr.Response.Header.Get("Retry-After")
		_, secondsErr := strconv.ParseUint(after, 10, 64)
		_, dateErr := http.ParseTime(after)
		if secondsErr == nil || dateErr == nil {
			return "wait until Retry-After (" + after + ") has elapsed"
		}
	}
	return "wait for the rate limit to clear"
}

const kernelSupportGuidance = "do not retry payment, delete, or replace the item. contact support@kernel.sh privately with project, vault, item key, status_reason and relevant event timestamps (never card data, api keys or capability urls) to reconcile the original operation and establish whether a new purchase is safe; do not assume a replacement purchase is safe or promise a resulting state"

const kernelTransactionHelp = "report one observed merchant outcome only when confirm_transaction is advertised. PENDING means the merchant explicitly confirms an accepted transaction is pending; ERROR means an explicit merchant transaction error, not transport loss or an ambiguous processing page. these are final reports, not polling states. unknown means no reliable merchant outcome: ask the user to check order confirmation, merchant account or statement, then report the confirmed outcome even after card expiry. never infer success from fill. if reporting fails or the response is lost, re-get and send the identical observed report once more only if confirm_transaction is freshly advertised; otherwise observe state/events (recorded, in flight or recovery). never repeat merchant checkout"

const kernelEligibilityHelp = "eligible=false means do not authorize. for network_token_pending, re-check later at most once in this attempt; network_token_unsupported or network_token_failed needs a different card. if still ineligible or unknown, ask the cardholder before enrolling a different card under a new wallet key; do not poll indefinitely or replay an uncertain purchase"

const kernelFundingStatusHelp = "funding_status is separate from purchase status. unavailable means the selected payment method is being removed or needs recovery, so authorize, fill, and confirmation are refused until it recovers. removed means the method is gone and this purchase cannot be paid; reconcile its prior outcome before creating a new purchase with another method. neither value rewrites what already happened to the purchase"

const kernelWalletHelp = `connected means the wallet is usable, even with no cards. invoke add_payment_method
when advertised to enroll a card: hosted returns a 30-minute cardholder link; --enrollment
server returns a 5-minute card_ingest url for the card's issuer backend when configured.
share card_enrollment privately with the intended cardholder; never open it for them.
invoke remove_payment_method to remove a card without disconnecting the wallet, even
when removing the last card. use kernel vaults wallets payment-methods to check each
card's eligibility before paying.

only wallets created before add_payment_method have a default card (id card). a pending
card's card_enrollment action is shown by wallets payment-methods, not on the wallet.
pending_authorization, degraded, and reconnect_required are wallet states for legacy
wallets awaiting an operator upgrade. reads preserve their state, and payments and
deletion are refused until the upgrade.`

const kernelReplacementHelp = "after user confirmation, delete only if the api permits it and create one new purchase item under a new key; reconcile unresolved outcomes first"

const kernelTerminalHelp = "merchant decline: report the observed DECLINED outcome when confirm_transaction is advertised. expired approval link or code before checkout: do not submit. if checkout was submitted, reconcile and report the observed outcome first (reporting may remain available after expiry). if never submitted, or after a confirmed decline, " + kernelReplacementHelp + "; ask for a different card or merchant after decline. unknown outcome: ask the user to check the merchant order page, email or statement and report only after they confirm; never guess or repeat checkout"
