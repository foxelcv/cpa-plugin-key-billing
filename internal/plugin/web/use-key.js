// "Use API key" dialog: ready-to-paste client setup, the visitor page link, a copy-all guide and a CC Switch import link.
const USE_KEY_CLIENTS = ["claude", "codex", "opencode"];
const USE_KEY_SYSTEMS = {
  claude: [["unix", "macOS / Linux"], ["cmd", "Windows CMD"], ["powershell", "PowerShell"]],
  codex: [["unix", "macOS / Linux"], ["windows", "Windows"]],
  opencode: [["unix", "macOS / Linux"], ["windows", "Windows"]]
};
const USE_KEY_PLUGIN_ID = "cpa-key-billing";
const USE_KEY_PROVIDER = "cpa";
const USE_KEY_DEFAULT_CODEX_MODEL = "gpt-5";
const useKeyState = { client: "claude", system: { claude: "unix", codex: "unix", opencode: "unix" }, generation: 0 };

function trimBaseURL(value) { return String(value || "").trim().replace(/\/+$/, ""); }

async function publicBaseURL() {
  try {
    const config = await api("GET", "/v0/management/plugins/" + USE_KEY_PLUGIN_ID + "/config", null);
    const configured = trimBaseURL(config?.public_base_url);
    if (/^https?:\/\/[^/?#]+/i.test(configured)) return configured;
  } catch (_) {}
  return location.origin;
}

function visitorPageURL(baseURL) { return baseURL + "/v0/resource/plugins/" + USE_KEY_PLUGIN_ID + "/ui"; }

function pickCodexModel(models) {
  const gpt = models.filter((id) => /^gpt-\d/.test(id) && !/mini|nano|image|audio|realtime|search/i.test(id));
  return gpt.sort((a, b) => compareModelId(b, a))[0] || USE_KEY_DEFAULT_CODEX_MODEL;
}

async function keyModels(key) {
  try {
    const result = await api("GET", "/v1/models", null, { key, timeoutMS: 10000 });
    return [...new Set((result?.data || []).map((row) => row.id).filter(Boolean))];
  } catch (_) { return []; }
}

function claudeEnvironment(ctx) {
  return [["ANTHROPIC_BASE_URL", ctx.baseURL], ["ANTHROPIC_AUTH_TOKEN", ctx.key], ["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1"]];
}

function claudeSettingsJSON(ctx) {
  return JSON.stringify(
    { $schema: "https://json.schemastore.org/claude-code-settings.json", env: Object.fromEntries(claudeEnvironment(ctx)) },
    null,
    2
  );
}

function claudeFiles(ctx, system) {
  const env = claudeEnvironment(ctx);
  const shells = {
    unix: ["Terminal", env.map(([name, value]) => `export ${name}="${value}"`)],
    cmd: ["Command Prompt", env.map(([name, value]) => `set ${name}=${value}`)],
    powershell: ["PowerShell", env.map(([name, value]) => `$env:${name}="${value}"`)]
  };
  const [shell, lines] = shells[system] || shells.unix;
  return [
    { path: shell, hint: m("ui.use_key_claude_env_hint"), content: lines.join("\n") },
    {
      path: system === "unix" ? "~/.claude/settings.json" : "%USERPROFILE%\\.claude\\settings.json",
      hint: m("ui.use_key_claude_settings_hint"),
      content: claudeSettingsJSON(ctx)
    }
  ];
}

function codexFiles(ctx, system) {
  const dir = system === "windows" ? "%USERPROFILE%\\.codex\\" : "~/.codex/";
  const config = [
    `model_provider = "${USE_KEY_PROVIDER}"`,
    `model = ${JSON.stringify(ctx.codexModel)}`,
    `model_reasoning_effort = "high"`,
    "",
    `[model_providers.${USE_KEY_PROVIDER}]`,
    `name = "CPA"`,
    `base_url = ${JSON.stringify(ctx.baseURL + "/v1")}`,
    `wire_api = "responses"`,
    `requires_openai_auth = true`
  ].join("\n");
  return [
    { path: dir + "config.toml", hint: m("ui.use_key_codex_config_hint"), content: config },
    { path: dir + "auth.json", content: JSON.stringify({ OPENAI_API_KEY: ctx.key }, null, 2) }
  ];
}

function openCodeFiles(ctx, system) {
  const claude = ctx.models.filter((id) => /^claude-/.test(id));
  const gpt = ctx.models.filter((id) => /^gpt-\d/.test(id));
  const provider = {};
  provider.anthropic = {
    options: { baseURL: ctx.baseURL + "/v1", apiKey: ctx.key },
    ...(claude.length ? { models: Object.fromEntries(claude.map((id) => [id, { name: id }])) } : {})
  };
  if (gpt.length) {
    provider.openai = {
      options: { baseURL: ctx.baseURL + "/v1", apiKey: ctx.key },
      models: Object.fromEntries(gpt.map((id) => [id, { name: id, options: { store: false } }]))
    };
  }
  return [
    {
      path: system === "windows" ? "%USERPROFILE%\\.config\\opencode\\opencode.json" : "~/.config/opencode/opencode.json",
      hint: m("ui.use_key_opencode_hint"),
      content: JSON.stringify({ $schema: "https://opencode.ai/config.json", provider }, null, 2)
    }
  ];
}

function useKeyFiles(ctx, client, system) {
  if (client === "codex") return codexFiles(ctx, system);
  if (client === "opencode") return openCodeFiles(ctx, system);
  return claudeFiles(ctx, system);
}

function ccSwitchLink(ctx, app) {
  const entries = [["resource", "provider"], ["app", app], ["name", ctx.providerName], ["homepage", ctx.baseURL]];
  if (app === "codex") {
    entries.push(["model", ctx.codexModel], ["endpoint", ctx.baseURL], ["apiKey", ctx.key], ["configFormat", "json"]);
    const config = [
      `model_provider = "${USE_KEY_PROVIDER}"`,
      `model = ${JSON.stringify(ctx.codexModel)}`,
      "",
      `[model_providers.${USE_KEY_PROVIDER}]`,
      `name = "CPA"`,
      `base_url = ${JSON.stringify(ctx.baseURL + "/v1")}`,
      `wire_api = "responses"`,
      `requires_openai_auth = true`,
      ""
    ].join("\n");
    const bytes = new TextEncoder().encode(JSON.stringify({ config }));
    entries.push(["config", btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""))]);
  } else { entries.push(["endpoint", ctx.baseURL], ["apiKey", ctx.key], ["configFormat", "json"]); }
  return "ccswitch://v1/import?" + new URLSearchParams(entries).toString();
}

function useKeyGuide(ctx) {
  const lines = [
    String(m("ui.use_key_guide_title", { v0: ctx.name })),
    "",
    String(m("ui.use_key_guide_base_url")) + " " + ctx.baseURL,
    "API Key: " + ctx.key,
    String(m("ui.use_key_guide_usage")) + " " + ctx.visitorURL,
    String(m("ui.use_key_guide_usage_hint")),
    "",
    String(m("ui.use_key_guide_claude_title")),
    String(m("ui.use_key_guide_claude_settings")),
    claudeSettingsJSON(ctx),
    "",
    String(m("ui.use_key_guide_claude_env")),
    claudeFiles(ctx, "unix")[0].content,
    "",
    String(m("ui.use_key_guide_claude_ps")),
    claudeFiles(ctx, "powershell")[0].content,
    "",
    String(m("ui.use_key_guide_ccswitch")),
    ccSwitchLink(ctx, "claude"),
    "",
    String(m("ui.use_key_guide_footer"))
  ];
  return lines.join("\n");
}

// The short version: who, where, which key, where to check usage, and the plan's expiry in Beijing time.
function useKeyCompactGuide(ctx) {
  const line = (key, value) => {
    const label = String(m(key));
    return label + (label.endsWith("\uff1a") ? "" : " ") + value;
  };
  const lines = [
    String(m("ui.use_key_guide_title", { v0: ctx.name })),
    line("ui.use_key_guide_base_url", ctx.baseURL),
    line("ui.use_key_guide_api_key", ctx.key),
    line("ui.use_key_guide_usage", ctx.visitorURL),
    String(m("ui.use_key_guide_usage_hint"))
  ];
  if (ctx.expiresAt) lines.push(line("ui.use_key_guide_expires", beijingDateTime(ctx.expiresAt)));
  return lines.join("\n");
}

async function keyPlanExpiry(view) {
  if (!view?.plan_id) return "";
  let plan = (resources.admin.plans?.value || []).find((p) => p.id === view.plan_id);
  if (!plan) plan = ((await plugin("GET", "/plans").catch(() => null))?.plans || []).find((p) => p.id === view.plan_id);
  return plan?.expires_at || "";
}

function useKeyCodeBlock(file) {
  return el(
    "div",
    { class: "use-key-file" },
    el(
      "div",
      { class: "use-key-file-head" },
      el("span", { class: "mono small", text: file.path }),
      copyButton(m("ui.copy"), () => file.content)
    ),
    el("pre", { class: "use-key-code mono" }, file.content),
    file.hint ? el("p", { class: "muted small", text: file.hint }) : null
  );
}

function useKeyTabs(items, active, onSelect) {
  return el(
    "div",
    { class: "tabs", role: "tablist" },
    items.map(([id, label]) =>
      el("button", {
        type: "button",
        role: "tab",
        class: id === active ? "active" : "",
        "aria-selected": String(id === active),
        text: label,
        onclick: () => onSelect(id)
      })
    )
  );
}

function renderUseKeyDialog(ctx) {
  const client = useKeyState.client;
  const system = useKeyState.system[client];
  const clientLabels = { claude: "Claude Code", codex: "Codex CLI", opencode: "OpenCode" };
  const rerender = () => renderUseKeyDialog(ctx);
  const ccsApp = client === "codex" ? "codex" : "claude";
  $("use-key-content").replaceChildren(
    useKeyTabs(
      USE_KEY_CLIENTS.map((id) => [id, clientLabels[id]]),
      client,
      (id) => {
        useKeyState.client = id;
        rerender();
      }
    ),
    useKeyTabs(USE_KEY_SYSTEMS[client], system, (id) => {
      useKeyState.system[client] = id;
      rerender();
    }),
    el("div", { class: "use-key-files" }, useKeyFiles(ctx, client, system).map(useKeyCodeBlock)),
    el(
      "div",
      { class: "use-key-links" },
      el(
        "div",
        { class: "use-key-link-row" },
        el("span", { class: "muted small", text: m("ui.use_key_base_url") }),
        el("span", { class: "mono small", text: ctx.baseURL }),
        copyButton(m("ui.copy"), () => ctx.baseURL)
      ),
      el(
        "div",
        { class: "use-key-link-row" },
        el("span", { class: "muted small", text: m("ui.use_key_visitor_page") }),
        el("a", { class: "mono small", href: ctx.visitorURL, target: "_blank", rel: "noopener noreferrer", text: ctx.visitorURL }),
        copyButton(m("ui.copy"), () => ctx.visitorURL)
      ),
      el("p", { class: "muted small", text: m("ui.use_key_visitor_hint") }),
      el(
        "div",
        { class: "use-key-link-row" },
        el("a", {
          class: "button",
          href: ccSwitchLink(ctx, ccsApp),
          text: m("ui.use_key_import_ccswitch", { v0: ccsApp === "codex" ? "Codex" : "Claude" })
        }),
        copyButton(m("ui.use_key_copy_ccswitch_link"), () => ccSwitchLink(ctx, ccsApp))
      ),
      el("p", { class: "muted small", text: m("ui.use_key_ccswitch_hint") })
    )
  );
}

async function openUseKeyDialog(view) {
  const generation = ++useKeyState.generation;
  const key = await configuredAPIKey(view);
  const [baseURL, models, expiresAt] = await Promise.all([publicBaseURL(), keyModels(key), keyPlanExpiry(view)]);
  if (generation !== useKeyState.generation) return;
  const name = String(apiKeyIdentity(view).primary || "");
  const ctx = {
    key,
    name,
    baseURL,
    models,
    codexModel: pickCodexModel(models),
    visitorURL: visitorPageURL(baseURL),
    expiresAt,
    providerName: "CPA" + (name ? " - " + name : "")
  };
  const dialog = $("use-key-dialog");
  setText($("use-key-title"), m("ui.use_api_key_value", { v0: name }));
  $("use-key-copy-guide").onclick = () =>
    guard(async () => {
      await copyText(useKeyGuide(ctx));
      notify(m("ui.use_key_guide_copied"));
    });
  $("use-key-copy-compact").onclick = () =>
    guard(async () => {
      await copyText(useKeyCompactGuide(ctx));
      notify(m("ui.use_key_guide_copied"));
    });
  $("use-key-close").onclick = () => dialog.close();
  dialog.addEventListener(
    "close",
    () => {
      $("use-key-content").replaceChildren();
      useKeyState.generation++;
    },
    { once: true }
  );
  renderUseKeyDialog(ctx);
  closeHoverTooltip();
  dialog.showModal();
}
