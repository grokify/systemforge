package systemauth

import (
	"context"
	"net/http"
)

// mailHaltedMessage is what a person sees while sign-in mail is halted.
const mailHaltedMessage = "Sign-in by email is unavailable right now. Use another way to sign in, or try again later."

// allowSignInMail is allowSend for sign-in mail: it also refuses while
// sign-in mail is halted and counts the message against the deployment's
// budget (ADR-025). A refused send has been answered: the halted page, or
// the per-client limit's 429.
func (sl *socialLogin) allowSignInMail(w http.ResponseWriter, r *http.Request, email string) sendDecision {
	ctx := r.Context()
	if sl.mail.signInHalted(ctx) != nil {
		sl.renderMailHalted(w, r)
		return sendRefused
	}
	decision := sl.mail.allowSend(w, r, email)
	if decision != sendAllowed || sl.mail.budget == nil {
		return decision
	}
	ok, err := sl.mail.budget.spend(ctx)
	if err != nil {
		LoggerFromContext(ctx).Error("sign-in mail budget storage failed", "error", err)
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return sendFailed
	}
	if !ok {
		sl.renderMailHalted(w, r)
		return sendRefused
	}
	return sendAllowed
}

// emailAvailable reports whether email sign-in is configured and its mail
// is not halted.
func (sl *socialLogin) emailAvailable(ctx context.Context) bool {
	return sl.email != nil && sl.mail.signInHalted(ctx) == nil
}

// renderMailHalted answers 503 with a page pointing back to the other
// sign-in methods.
func (sl *socialLogin) renderMailHalted(w http.ResponseWriter, r *http.Request) {
	sl.renderEmailLogin(w, r, emailLoginView{
		Title:   "Sign-in by email is unavailable",
		Error:   mailHaltedMessage,
		Restart: true,
		status:  http.StatusServiceUnavailable,
	})
}
