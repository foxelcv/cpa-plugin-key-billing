const VISITOR_PRICE_FIELDS = ["input_per_1m", "output_per_1m", "cache_read_per_1m", "cache_write_per_1m"];
let visitorModelTerm = "";

function readVisitorModelUsage(reload) {
  return visitorQueries.models.read(
    VISITOR_USAGE_MODE,
    () => accountAPI("/usage/models?" + new URLSearchParams(recentTimeRange(VISITOR_USAGE_MODE))),
    reload
  );
}

function renderVisitorPrices() {
  const target = $("visitor-prices");
  const data = resources.account;
  if (visitorPending(target, [data.models, data.catalog], [360])) return;
  target.replaceChildren(
    visitorCard([m("ui.model_pricing"), visitorNote(m("ui.per_1m_tokens"))], {
      extra: el("input", {
        type: "search",
        autocomplete: "off",
        placeholder: m("visitor.search_models"),
        "aria-label": m("visitor.search_models"),
        value: visitorModelTerm,
        oninput: (event) => {
          visitorModelTerm = event.target.value;
          renderVisitorPriceList();
        }
      }),
      bodyClass: "flush",
      body: el("div", { id: "visitor-price-list" })
    })
  );
  renderVisitorPriceList();
}

function renderVisitorPriceList() {
  const data = resources.account;
  const term = visitorModelTerm.trim().toLocaleLowerCase();
  const usage = new Map((visitorQueries.models.value?.models || []).map((row) => [row.model.toLowerCase(), row]));
  const prices = new Map(data.catalog.value.prices.map((price) => [price.model_id.toLowerCase(), price]));
  const models = data.models.value.filter((model) => model.toLocaleLowerCase().includes(term)).map((model) => {
    const price = prices.get(model.toLowerCase());
    return { model, price: price && price.source !== "none" ? price : null, usage: usage.get(model.toLowerCase()) };
  });
  const priced = models.filter(({ price }) => price)
    .sort((a, b) => (b.usage?.cost_usd || 0) - (a.usage?.cost_usd || 0) || compareModelId(a.model, b.model));
  const unpriced = models.filter(({ price }) => !price);
  $("visitor-price-list").replaceChildren(
    ...[
      priced.length > 0 && el("div", { class: "visitor-table-scroll" }, renderVisitorPriceTable(priced)),
      !priced.length && el("div", { class: "visitor-none" }, term ? m("ui.no_matches") : m("ui.no_model_prices")),
      unpriced.length > 0 &&
        el(
          "details",
          { class: "visitor-details visitor-unpriced", open: term ? "" : null },
          el(
            "summary",
            {},
            data.profile.value?.can_use_unpriced_models ? m("visitor.unpriced_free") : m("visitor.unpriced_unavailable"),
            el("span", { class: "count-badge" }, int(unpriced.length))
          ),
          settingsChipList(unpriced.map(({ model }) => ({ text: model, iconName: "astroid" })))
        )
    ].filter(Boolean)
  );
}

function renderVisitorPriceTable(rows) {
  const labels = [m("ui.input"), m("ui.output"), m("ui.cache_read"), m("ui.cache_write"), m("visitor.cost_30_days")];
  return el(
    "table",
    { class: "visitor-table visitor-price-table" },
    el(
      "thead",
      {},
      el("tr", {}, el("th", { scope: "col" }, m("ui.model")), labels.map((label) => el("th", { scope: "col", class: "num" }, label)))
    ),
    el(
      "tbody",
      {},
      rows.map(({ model, price, usage }) => {
        const long = price.long_context;
        const cells = VISITOR_PRICE_FIELDS.map((field) => [
          el("span", {}, priceRateValue(price, field)),
          long?.[field] != null && el("small", {}, priceRateValue({ ...price, ...long }, field, long[field]))
        ]);
        cells.push(usage?.requests ? el("b", {}, visitorMoney(usage.cost_usd, usage.charged_in)) : visitorNote("—"));
        return el(
          "tr",
          {},
          el(
            "td",
            {},
            el("b", { class: "visitor-model-name" }, model),
            long && el("small", {}, m("ui.long_context"), " >" + tokenThreshold(long.threshold_input_tokens))
          ),
          cells.map((cell, index) => el("td", { class: "num", "data-label": labels[index] }, cell))
        );
      })
    )
  );
}

function renderVisitorAccess() {
  const target = $("visitor-access");
  const data = resources.account.routing;
  if (visitorPending(target, [data], [160])) return;
  target.replaceChildren(visitorCard(m("ui.access_permissions"), { body: renderAccountAccess(data.value) }));
}

function renderVisitorProviders() {
  const target = $("visitor-providers");
  const query = aiProvidersQueries.account;
  if (visitorPending(target, [query], [160])) return;
  const providers = query.value.filter((provider) => !provider.disabled);
  target.replaceChildren(
    visitorCard(m("ui.ai_providers"), {
      extra: visitorNote(m("visitor.this_key_30_days")),
      body: providers.length
        ? providers.map(renderVisitorProvider)
        : el("div", { class: "visitor-cell visitor-none" }, m("visitor.no_providers"))
    })
  );
}

function renderVisitorProvider(provider) {
  const baseURL = provider.base_url.replace(/^https:\/\//i, "");
  const usage = provider.usage && credentialUsageSummary(provider.usage);
  const balances = provider.balance?.balances || [];
  return el(
    "div",
    { class: "visitor-cell visitor-provider" },
    el(
      "div",
      { class: "visitor-provider-head" },
      providerIcon(AI_PROVIDER_TYPES.find((kind) => kind.type === provider.type)?.brand),
      el(
        "span",
        { class: "visitor-account-name" },
        el("b", { class: "visitor-name" + (provider.note ? " mask-blur" : "") }, provider.note || baseURL || m("ui.default_base_url")),
        el(
          "span",
          { class: "visitor-account-meta" },
          el("span", {}, provider.name || provider.type),
          provider.key_preview && el("span", { class: "mono mask-blur" }, provider.key_preview)
        )
      )
    ),
    el(
      "dl",
      { class: "visitor-provider-facts" },
      [
        [
          m("ui.balance"),
          balances.length
            ? balances.map((balance) => el("span", {}, formatBalance(balance.amount, balance.currency)))
            : m("ui.balance_not_queried"),
          balances.length > 0 && provider.balance.fetched_at && compactResetDate(new Date(provider.balance.fetched_at))
        ],
        [m("ui.cost"), usage ? visitorMoney(provider.usage.cost_usd, provider.usage.charged_in) : "—"],
        [
          m("ui.requests"),
          usage ? int(usage.requests) : "—",
          usage?.requests > 0 && m("visitor.success_rate_value", { v0: usage.successRate })
        ]
      ].map(([label, value, caption]) =>
        el("div", {}, el("dt", {}, label), el("dd", {}, value, caption && el("span", { class: "visitor-caption" }, caption)))
      )
    )
  );
}
