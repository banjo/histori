package redact

// pattern is a named credential regex. When the regex has a capture group
// named "secret", only that span is replaced, so a variable name or flag in
// front of a value survives; otherwise the whole match is replaced.
//
// The vendor formats are ported from Atuin's secrets filter
// (atuinsh/atuin crates/atuin-common/src/secrets/vendors.rs), translated to
// RE2 syntax. The structural patterns (PEM, Bearer, assignments, URL
// passwords) are written for this project.
type pattern struct {
	name  string
	regex string
}

var builtinPatterns = []pattern{
	// Structural.
	{"PEM private key", `(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`},
	{"PEM private key (unterminated)", `(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----[A-Za-z0-9+/=\s]{40,}`},
	{"Bearer token", `(?i)\bbearer\s+(?P<secret>[A-Za-z0-9._~+/=-]{8,})`},
	{"Basic auth header", `(?i)\bauthorization:\s*basic\s+(?P<secret>[A-Za-z0-9+/=]{8,})`},
	{"URL password", `\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@"']+:(?P<secret>[^\s@/"']{3,})@`},
	{"secret assignment", `(?i)\b[A-Z0-9_.-]*(?:SECRET|TOKEN|PASSWORD|PASSWD|PASSPHRASE|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY|CLIENT_?SECRET|AUTH_?KEY|CREDENTIALS?)[A-Z0-9_]*["']?\s*(?::=|=>|=|:)\s*(?P<secret>"[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"',;)\]}]{4,})`},

	// GitHub.
	{"GitHub token", `(?P<secret>gh[pousr]_[A-Za-z0-9]{36,255})`},
	{"GitHub fine-grained token", `(?P<secret>github_pat_[A-Za-z0-9_]{22,255})`},
	// AWS.
	{"AWS access key id", `\b(?P<secret>(?:AKIA|ASIA|ABIA|ACCA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA|APKA)[0-9A-Z]{16})\b`},
	{"AWS secret key", `(?i)aws.{0,20}?(?:secret|key).{0,20}?['"=:\s]\s*(?P<secret>[A-Za-z0-9/+]{40})\b`},
	// Discord.
	{"Discord bot token", `\b(?P<secret>[MNO][A-Za-z0-9_-]{23,27}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,40})\b`},
	{"Discord webhook", `(?P<secret>https://(?:ptb\.|canary\.)?discord(?:app)?\.com/api/webhooks/[0-9]+/[A-Za-z0-9_-]{30,})`},

	// Ported from Atuin vendors.rs.
	{"Anthropic API key", `(?P<secret>sk-ant-(?:api|admin|oat|ort)[0-9]{2}-[A-Za-z0-9_-]{60,})`},
	{"OpenAI API key", `(?P<secret>sk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{20,}T3BlbkFJ[A-Za-z0-9_-]{20,}|sk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{60,}|sk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20})`},
	{"OpenRouter API key", `(?P<secret>sk-or-v1-[a-f0-9]{64})`},
	{"Groq API key", `(?P<secret>gsk_[A-Za-z0-9]{52})`},
	{"xAI API key", `(?P<secret>xai-[A-Za-z0-9]{60,})`},
	{"Perplexity API key", `(?P<secret>pplx-[A-Za-z0-9]{48})`},
	{"Google API key", `(?P<secret>AIza[0-9A-Za-z_-]{35})`},
	{"Hugging Face token", `(?P<secret>hf_[A-Za-z]{34}|api_org_[A-Za-z]{34})`},
	{"DigitalOcean token", `(?P<secret>do[opr]_v1_[a-f0-9]{64})`},
	{"SendGrid API key", `(?P<secret>SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43})`},
	{"Linear API key", `(?P<secret>lin_api_[A-Za-z0-9]{40})`},
	{"Notion token", `(?P<secret>ntn_[0-9]{11}[A-Za-z0-9]{35})`},
	{"age secret key", `(?P<secret>AGE-SECRET-KEY-1[QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L]{58})`},
	{"Slack token", `(?P<secret>xox[bpe](?:-[0-9]{10,13}){2,3}-[A-Za-z0-9-]{24,34}|xapp-[0-9]-[A-Z0-9]+-[0-9]+-[a-z0-9]+|xoxe(?:\.xox[bp])?-[0-9]-[A-Za-z0-9]{60,}|xox[ar]-(?:[0-9]-)?[0-9a-zA-Z]{8,48}|xox[os]-[0-9]+-[0-9]+-[0-9]+-[a-fA-F0-9]+)`},
	{"Slack webhook", `hooks\.slack\.com/services/(?P<secret>T[a-zA-Z0-9_]{8,12}/B[a-zA-Z0-9_]{8,12}/[a-zA-Z0-9_]{24})`},
	{"GitLab token", `(?P<secret>glpat-[A-Za-z0-9_-]{20,}(?:\.[0-9a-z]{9})?|glptt-[0-9a-f]{40}|glrt-[A-Za-z0-9_-]{20,})`},
	{"HashiCorp Vault token", `(?P<secret>hvs\.[A-Za-z0-9_-]{60,}|hvb\.[A-Za-z0-9_-]{60,})`},
	{"Stripe key", `(?P<secret>[rs]k_(?:live|test)_[A-Za-z0-9]{24,}|sk_prod_[A-Za-z0-9]{24,})`},
	{"Docker Hub token", `(?P<secret>dckr_pat_[A-Za-z0-9_-]{27})`},
	{"Tailscale key", `(?P<secret>tskey-(?:api|auth|client|scim|webhook)-[A-Za-z0-9]{8,}-[A-Za-z0-9]{20,})`},
	{"Telegram bot token", `\b(?P<secret>[0-9]{8,10}:AA[A-Za-z0-9_-]{33})`},
	{"Supabase secret key", `(?P<secret>sb_secret_[A-Za-z0-9_-]{31,}|sbp_[a-f0-9]{40})`},
	{"npm token", `(?P<secret>npm_[A-Za-z0-9]{36})`},
	{"JWT", `\b(?P<secret>eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`},
	{"sk- prefixed API key", `\b(?P<secret>sk-[A-Za-z0-9_-]{32,})`},
}
