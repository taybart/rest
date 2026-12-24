package request

type Config struct {
	NoFollowRedirect    bool   `hcl:"no_follow_redirect,optional"`
	NoCookies           bool   `hcl:"no_cookies,optional"`
	UserAgent           string `hcl:"user_agent,optional"`
	InsecureNoVerifyTLS bool   `hcl:"insecure_no_verify_tls,optional"`
	NamespaceImports    bool   `hcl:"namespace_imports,optional"`
	SkipImported        bool   `hcl:"skip_imported,optional"`
	NoFlags             bool   `hcl:"no_flags,optional"`
	DefaultContentType  bool   `hcl:"default_content_type,optional"`
	DefaultLanguage     string `hcl:"default_language,optional"`
	// Timeout is for requests that don't set their own (see Request.Timeout)
	Timeout string `hcl:"timeout,optional"`
}

func DefaultConfig() Config {
	return Config{
		NoFollowRedirect:    false,
		NoCookies:           false,
		UserAgent:           "rest-client/1.0",
		InsecureNoVerifyTLS: false,
		NamespaceImports:    true,
		SkipImported:        false,
		NoFlags:             false,
		DefaultContentType:  true,
	}
}
