package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/engine"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

const fullConfig = `
server:
  url: http://localhost:13000
  setupToken: { env: SETUP_TOKEN }
  admin:
    username: admin
    name: Admin
    email: admin@example.com
    password: { env: ADMIN_PASSWORD }

settings:
  general:
    allow_registration: false
    opds_enabled: false
    max_upload_size_mb: 200
  uploadFilePattern: "{title}"
  invitationLifetimeMinutes: 1440
  startingPermissions: [library_download]
  defaultLibraryAccess:
    - ref: "library:Books"
  apiKeys:
    enabled: true
    maxLifetimeDays: 365

libraries:
  - name: Books
    icon: book
    folders: [/books/ebooks]
    watch: true
  - name: Audio
    icon: headphones
    folders: [/books/audio]

oidcProviders:
  - slug: authentik
    displayName: Authentik
    enabled: true
    issuerUri: http://localhost:9000/application/o/bookorbit/
    clientId: bookorbit
    clientSecret: { env: OIDC_SECRET }
    groupMappings:
      - oidcGroupClaim: admins
        permissionName: manage_users

email:
  providers:
    - name: Mailgun
      host: smtp.example.com
      port: 587
      username: me
      password: { env: SMTP_PASSWORD }
      auth: true
      ssl: false
      startTls: true
      tlsRejectUnauthorized: true
      isDefault: true
      isSystemProvider: true

metadata:
  providers:
    google:
      enabled: true
      apiKey: { env: GOOGLE_KEY }
    kobo:
      country: gb
  global:
    options:
      genres:
        mode: merge
        blocklist: [fiction]
  libraries:
    Books:
      title:
        enabled: false
        providers: [google]
        mergeStrategy: overwriteIfProvided
  scoreWeights:
    title: 11

autoFetch:
  global:
    enabled: true
    triggerOnImport: true
    conditions:
      scoreThreshold:
        enabled: true
        threshold: 70
  libraries:
    Books:
      enabled: true

libraryDock:
  settings:
    autoFinalizeEnabled: true
    autoFinalizeThreshold: 90
    autoFinalizeLibraryId:
      ref: "library:Books"
    autoFinalizeFolderId:
      ref: "libraryFolder:Books:/books/ebooks"
  libraries:
    Books:
      folderName: Books
      targetFolderId:
        ref: "libraryFolder:Books:/books/ebooks"
      autoJoin: true

ai:
  connections:
    - name: local
      apiType: openai-chat
      baseUrl: http://localhost:11434/v1
      key: { env: AI_KEY }
      headers:
        - name: X-Org
          value: abc
  slots:
    fast:
      connectionId:
        ref: "aiConnection:local"
      model: gpt-x
  budget:
    monthlyBudget: 10
  features:
    story-guides:
      limits:
        maxWords: 300000

bookRequests:
  automation:
    autoGrabEnabled: true
    destinations:
      ebook:
        libraryId:
          ref: "library:Books"
        folderId: null
  indexerManagers:
    - name: Prowlarr
      type: prowlarr
      baseUrl: http://localhost:9696
      credential: { env: PROWLARR_KEY }
      allowPrivateAddress: true
  indexers:
    - name: Torz
      adapterType: torznab
      baseUrl: http://localhost:9117/api
      credential: { env: TORZ_KEY }
      allowPrivateAddress: true
  downloadClients:
    - name: qbit
      adapterType: qbittorrent
      baseUrl: http://localhost:8080
      username: admin
      password: { env: QBIT_PASSWORD }
      allowPrivateAddress: true
      pathMappings:
        - remotePath: /downloads
          localPath: /downloads
`

var secretEnv = map[string]string{
	"SETUP_TOKEN":    setupToken,
	"ADMIN_PASSWORD": adminPass,
	"OIDC_SECRET":    "oidc-secret-value",
	"SMTP_PASSWORD":  "smtp-password-value",
	"GOOGLE_KEY":     "google-key-value",
	"AI_KEY":         "sk-ai-key-value",
	"PROWLARR_KEY":   "prowlarr-key-value",
	"TORZ_KEY":       "torz-key-value",
	"QBIT_PASSWORD":  "qbit-password-value",
}

func cliEnv() []string {
	var out []string
	for k, v := range secretEnv {
		out = append(out, k+"="+v)
	}
	return out
}

func TestLifecycle(t *testing.T) {
	freshServer(t)

	t.Run("headless bootstrap from an empty server", func(t *testing.T) {
		plan := runCLI(t, fullConfig, cliEnv(), "plan")
		if plan.exit != 2 || !strings.Contains(plan.stdout, "create    server/admin") {
			t.Fatalf("plan on a fresh server should only propose the admin: exit=%d\n%s\n%s", plan.exit, plan.stdout, plan.stderr)
		}
		if resp := runCLI(t, fullConfig, cliEnv(), "plan"); resp.exit != 2 {
			t.Fatal("plan must not create the administrator")
		}
		apply := runCLI(t, fullConfig, cliEnv(), "apply")
		if apply.exit != 0 {
			t.Fatalf("apply failed: exit=%d\n%s\n%s", apply.exit, apply.stdout, apply.stderr)
		}
		if !strings.Contains(apply.stderr, "created first-run administrator") {
			t.Fatalf("expected the administrator to be created:\n%s", apply.stderr)
		}
	})

	s := newSession(t, fullConfig, secretEnv)

	t.Run("a second plan is clean", func(t *testing.T) {
		report := s.cycle(fullConfig, false, false)
		if report.Drift() != 0 {
			t.Fatalf("expected no drift after apply:\n%s", describe(report))
		}
	})

	t.Run("configured values reach the server", func(t *testing.T) {
		rows := s.get("/app-settings")
		if settingValue(t, rows, "opds_enabled") != "false" || settingValue(t, rows, "max_upload_size_mb") != "200" {
			t.Fatal("general settings were not applied")
		}
		libs := names(s.get("/libraries"), "name")
		if !contains(libs, "Books") || !contains(libs, "Audio") {
			t.Fatalf("libraries = %v", libs)
		}
		providers := s.get("/app-settings/oidc/providers").(jsonv.Array)
		oidc := providers[0].(jsonv.Object)
		if oidc["clientSecret"] != jsonv.String("oidc-secret-value") {
			t.Fatal("the OIDC client secret was not applied from the environment")
		}
		mail := s.get("/email/providers").(jsonv.Array)[0].(jsonv.Object)
		if mail["isSystemProvider"] != jsonv.Bool(true) || mail["hasPassword"] != jsonv.Bool(true) {
			t.Fatalf("email provider not configured: %s", jsonv.Describe(mail))
		}
		if got := names(s.get("/admin/download-clients").(jsonv.Object)["clients"], "name"); !contains(got, "qbit") {
			t.Fatalf("download clients = %v", got)
		}
	})

	t.Run("manual changes are detected and reverted", func(t *testing.T) {
		s.send("PATCH", "/app-settings/opds_enabled", jsonv.Object{"value": jsonv.String("true")})
		s.send("PUT", "/app-settings/oidc/providers/authentik", jsonv.Object{"displayName": jsonv.String("Hacked")})
		report := s.cycle(fullConfig, false, false)
		if report.Drift() != 2 {
			t.Fatalf("expected exactly the two tampered fields:\n%s", describe(report))
		}
		s.cycle(fullConfig, true, false)
		if again := s.cycle(fullConfig, false, false); again.Drift() != 0 {
			t.Fatalf("drift remains after apply:\n%s", describe(again))
		}
		if settingValue(t, s.get("/app-settings"), "opds_enabled") != "false" {
			t.Fatal("opds_enabled was not restored")
		}
	})

	t.Run("strict mode resets omitted fields to their defaults", func(t *testing.T) {
		trimmed := strings.Replace(fullConfig, "    max_upload_size_mb: 200\n", "", 1)
		report := s.cycle(trimmed, true, false)
		if report.Drift() != 1 {
			t.Fatalf("expected one reset:\n%s", describe(report))
		}
		if got := settingValue(t, s.get("/app-settings"), "max_upload_size_mb"); got != "4096" {
			t.Fatalf("max_upload_size_mb = %s, want the server default 4096", got)
		}
	})

	reduce := func(sections jsonv.Object) {
		libs := sections["libraries"].(jsonv.Array)
		sections["libraries"] = libs[:1]
		jsonv.Set(sections, []string{"email", "providers"}, jsonv.Array{})
		oidc := sections["oidcProviders"].(jsonv.Array)[0].(jsonv.Object)
		oidc["groupMappings"] = jsonv.Array{}
		jsonv.Set(sections, []string{"libraryDock", "libraries"}, jsonv.Object{})
		jsonv.Set(sections, []string{"metadata", "libraries"}, jsonv.Object{})
		jsonv.Set(sections, []string{"autoFetch", "libraries"}, jsonv.Object{})
		jsonv.Set(sections, []string{"ai", "connections"}, jsonv.Array{})
		jsonv.Set(sections, []string{"ai", "slots"}, jsonv.Object{})
	}

	t.Run("without prune, extra resources are only reported", func(t *testing.T) {
		report := s.cycleMutated(fullConfig, reduce, true, false)
		unmanaged := 0
		for _, c := range report.Changes {
			if c.Action == engine.ActionUnmanaged {
				unmanaged++
			}
			if c.Action == engine.ActionDelete {
				t.Fatalf("nothing may be deleted without prune: %s", c)
			}
		}
		if unmanaged == 0 {
			t.Fatalf("expected unmanaged resources to be listed:\n%s", describe(report))
		}
		if !contains(names(s.get("/libraries"), "name"), "Audio") {
			t.Fatal("the Audio library was deleted without prune")
		}
		if len(s.get("/email/providers").(jsonv.Array)) != 1 {
			t.Fatal("the email provider was deleted without prune")
		}
	})

	t.Run("with prune, extra resources are removed and settings are reset", func(t *testing.T) {
		s.cycleMutated(fullConfig, reduce, true, true)
		if contains(names(s.get("/libraries"), "name"), "Audio") {
			t.Fatal("the Audio library should have been pruned")
		}
		if len(s.get("/email/providers").(jsonv.Array)) != 0 {
			t.Fatal("the email provider should have been pruned")
		}
		if len(s.get("/admin/ai/connections").(jsonv.Array)) != 0 {
			t.Fatal("the AI connection should have been pruned")
		}
		mappings := s.get("/app-settings/oidc/providers/authentik/group-mappings").(jsonv.Array)
		if len(mappings) != 0 {
			t.Fatalf("group mappings should have been pruned: %s", jsonv.Describe(mappings))
		}
		overrides := s.get("/metadata-preferences/libraries/1").(jsonv.Object)
		if !jsonv.IsNull(overrides["overrides"]) {
			t.Fatal("the per-library metadata override should have been reset")
		}
		docks := s.get("/book-dock/docks/admin").(jsonv.Object)["libraries"].(jsonv.Array)
		if dock, ok := docks[0].(jsonv.Object)["dock"].(jsonv.Object); ok && dock["enabled"] == jsonv.Bool(true) {
			t.Fatal("the library dock should have been disabled")
		}
		if again := s.cycleMutated(fullConfig, reduce, false, true); again.Drift() != 0 {
			t.Fatalf("prune did not converge:\n%s", describe(again))
		}
	})

	t.Run("the CLI reports invalid credentials once without retrying", func(t *testing.T) {
		wrong := strings.Replace(fullConfig, "{ env: ADMIN_PASSWORD }", "WrongPassw0rd", 1)
		res := runCLI(t, wrong, cliEnv(), "apply")
		if res.exit != 1 || !strings.Contains(res.stderr, "invalid credentials") {
			t.Fatalf("exit=%d stderr=%s", res.exit, res.stderr)
		}
		if _, err := s.rec.Client().JSON(context.Background(), "GET", "/libraries", nil); err != nil {
			t.Fatalf("the admin must not be locked out after a single failure: %v", err)
		}
	})

	t.Run("the CLI rejects an invalid config before touching the server", func(t *testing.T) {
		bad := strings.Replace(fullConfig, "    watch: true\n", "    watchh: true\n", 1)
		res := runCLI(t, bad, cliEnv(), "validate")
		if res.exit != 1 || !strings.Contains(res.stderr, "watchh") {
			t.Fatalf("exit=%d stderr=%s", res.exit, res.stderr)
		}
	})
}

func removeBlock(doc, startMarker, endMarker string) string {
	start := strings.Index(doc, startMarker)
	end := strings.Index(doc, endMarker)
	if start < 0 || end < 0 || end < start {
		return doc
	}
	return doc[:start] + doc[end:]
}
