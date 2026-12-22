function renderAccountProfile() {
  const profile = resources.account.profile.value;
  const tracked = profile?.tracked === true;
  $("account-untracked").classList.toggle("hidden", !profile || tracked);
  $("app").classList.toggle("untracked", !tracked);
  if (tracked) {
    const { primary, secondary } = apiKeyIdentity(profile.identity || {});
    $("account-identity").replaceChildren(el("b", {}, displayText(primary)), secondary ? el("span", {}, secondary) : "");
  } else closeSharedTimePopover();
  return tracked;
}

function renderAccountAccess(access) {
  const accountCredentialLabel = (item, state) => {
    const name = window.billingI18n.serverMessage(item.name_message, item.name);
    return {
      text: item.provider_wide
        ? credentialProviderLabel(item)
        : item.status === "missing"
          ? name ? maskedLabelText(name) : m("ui.the_selected_upstream_credential_is_currently_unavailable")
          : maskedTailText(item.provider_name, name || m("ui.credential_unavailable")),
      tag: item.provider_wide ? m("ui.entire_category") : "",
      iconName: credentialIcon(item),
      state: item.denied ? "deny" : state
    };
  };
  const deniedModels = new Set((access.denied_models || []).map((model) => model.toLowerCase()));
  const modelItems = access.models.map((text) => ({
    text,
    state: deniedModels.has(text.toLowerCase()) ? "deny" : "allow",
    iconName: "astroid"
  }));
  const allModels =
    access.credentials.length || access.denied_credentials.length ? m("ui.all_models_within_credential_access") : m("ui.all_models");
  if (!modelItems.length) modelItems.push({ text: allModels, iconName: "astroid" });
  for (const text of access.denied_models || [])
    if (!access.models.some((model) => model.toLowerCase() === text.toLowerCase()))
      modelItems.push({ text, state: "deny", iconName: "astroid" });
  const credentialItems = access.credentials.map((item) => accountCredentialLabel(item, "allow"));
  if (!credentialItems.length) credentialItems.push({ text: m("ui.all_credentials") });
  const credentialKey = (item) => JSON.stringify([item.source, item.provider, !!item.provider_wide, item.name]);
  const deniedCredentials = new Set(access.credentials.filter((item) => item.denied).map(credentialKey));
  for (const item of access.denied_credentials || []) {
    const key = credentialKey(item);
    if (deniedCredentials.has(key)) continue;
    deniedCredentials.add(key);
    credentialItems.push(accountCredentialLabel(item, "deny"));
  }
  const nodes = [
    el(
      "div",
      { class: "account-access-summary" },
      el(
        "div",
        { class: "inset-card" },
        el("div", { class: "account-access-scope-label", text: m("ui.model_access") }),
        settingsChipList(modelItems)
      ),
      el(
        "div",
        { class: "inset-card" },
        el("div", { class: "account-access-scope-label", text: m("ui.credential_access") }),
        settingsChipList(credentialItems)
      )
    )
  ];
  if (access.warnings?.length)
    nodes.push(
      el(
        "div",
        { class: "account-access-warnings" },
        access.warnings.map((warning, index) =>
          el("span", { class: "tag warn", text: window.billingI18n.serverMessage(access.warning_messages?.[index], warning) })
        )
      )
    );
  return el("div", { class: "display-contents" }, nodes);
}
