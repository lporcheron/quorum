package templates

import "context"

type chromeKey int

const (
	ctxInstanceName chromeKey = iota
	ctxCurrentPath
	ctxCSRF
	ctxIsInstanceAdmin
	ctxTheme
	ctxSignIn
)

// WithChrome attaches the per-request page chrome (instance name,
// current path for the language switcher, CSRF token, instance-admin
// flag, whether any sign-in method exists) to the render context.
func WithChrome(ctx context.Context, instanceName, path, csrf string, isInstanceAdmin bool, theme string, signIn bool) context.Context {
	ctx = context.WithValue(ctx, ctxSignIn, signIn)
	ctx = context.WithValue(ctx, ctxInstanceName, instanceName)
	ctx = context.WithValue(ctx, ctxCurrentPath, path)
	ctx = context.WithValue(ctx, ctxCSRF, csrf)
	ctx = context.WithValue(ctx, ctxIsInstanceAdmin, isInstanceAdmin)
	return context.WithValue(ctx, ctxTheme, theme)
}

// theme is the forced theme ("light"/"dark"), empty for system.
func theme(ctx context.Context) string {
	v, _ := ctx.Value(ctxTheme).(string)
	return v
}

// signInAvailable is false on an instance with neither an identity
// provider nor email: sign-in links would lead nowhere.
func signInAvailable(ctx context.Context) bool {
	v, _ := ctx.Value(ctxSignIn).(bool)
	return v
}

func isInstanceAdmin(ctx context.Context) bool {
	v, _ := ctx.Value(ctxIsInstanceAdmin).(bool)
	return v
}

func csrfValue(ctx context.Context) string {
	v, _ := ctx.Value(ctxCSRF).(string)
	return v
}

func instanceName(ctx context.Context) string {
	if v, _ := ctx.Value(ctxInstanceName).(string); v != "" {
		return v
	}
	return "Quorum"
}

// WithInstanceName is the part of the chrome an email needs: the name
// its footer signs with.
func WithInstanceName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, ctxInstanceName, name)
}

// pageTitle suffixes a page title with the instance's name.
func pageTitle(ctx context.Context, title string) string {
	return title + " — " + instanceName(ctx)
}

func currentPath(ctx context.Context) string {
	v, _ := ctx.Value(ctxCurrentPath).(string)
	return v
}
