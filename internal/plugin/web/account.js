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
  const deniedModels = new Set((access.denied_models || []).map((model) => model.toLowerCase()));
  const modelItems = access.models.map((text) => ({
    text,
    state: deniedModels.has(text.toLowerCase()) ? "deny" : "allow",
    iconName: "astroid"
  }));
  const allModels = access.credentials_restricted ? m("ui.all_models_within_credential_access") : m("ui.all_models");
  if (!modelItems.length) modelItems.push({ text: allModels, iconName: "astroid" });
  for (const text of access.denied_models || [])
    if (!access.models.some((model) => model.toLowerCase() === text.toLowerCase()))
      modelItems.push({ text, state: "deny", iconName: "astroid" });
  const credentialItems = access.credentials_restricted
    ? access.credentials.map((item) => ({
        text: item.name ? maskedTailText(item.provider_name, item.name) : item.provider_name,
        iconName: credentialIcon(item),
        state: "allow"
      }))
    : [{ text: m("ui.all_credentials") }];
  // A restricted key with nothing to use must not read as unrestricted.
  if (!credentialItems.length) credentialItems.push({ text: m("ui.no_credential_available") });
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
