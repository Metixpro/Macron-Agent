import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties } from "react";
import { errorText, openSettings, useMarketplacePrompt } from "../../actions";
import { server } from "../../api";
import { useT } from "../../i18n";
import { Icon } from "../../icons";
import { useStore } from "../../store";
import type {
  MarketplaceApp,
  MarketplaceCatalogResponse,
  MarketplaceConnectorState,
  MarketplaceSkillListing,
  MarketplaceStateResponse,
  Plugin,
  SkillView,
  TelegramRemoteDeployment,
} from "../../types";
import { StarBuddy } from "../StarBuddy";
import { AppMark } from "./AppMark";
import { McpConnectModal } from "./McpConnectModal";

type Tab = "apps" | "skills";

type Route =
  | { kind: "browse"; tab: Tab }
  | { kind: "group"; category: string }
  | { kind: "app"; slug: string }
  | { kind: "custom"; pluginKey: string }
  | { kind: "skill"; slug: string };

const CATEGORY_ORDER: { id: string; label: string }[] = [
  { id: "productivity", label: "Productivity" },
  { id: "coding", label: "Coding & Dev" },
  { id: "automation", label: "Automation" },
  { id: "data-analytics", label: "Data & Analytics" },
  { id: "documents", label: "Documents" },
  { id: "design", label: "Design" },
  { id: "research", label: "Research" },
  { id: "other", label: "Other" },
];

const CATEGORY_LABEL_MAP: Record<string, string> = {
  featured: "Featured",
  ...Object.fromEntries(CATEGORY_ORDER.map((c) => [c.id, c.label])),
};

const PREVIEW_LIMIT = 6;

const GRADIENT_PALETTE = [
  "#0ea5e9",
  "#6366f1",
  "#8b5cf6",
  "#ec4899",
  "#f97316",
  "#14b8a6",
  "#22c55e",
  "#3b82f6",
];

function seedGradientStyle(seed: string): CSSProperties {
  let h1 = 2166136261;
  for (let i = 0; i < seed.length; i++) {
    h1 ^= seed.charCodeAt(i);
    h1 = Math.imul(h1, 16777619);
  }
  const c1 = GRADIENT_PALETTE[Math.abs(h1) % GRADIENT_PALETTE.length];
  const c2 = GRADIENT_PALETTE[Math.abs(h1 >> 5) % GRADIENT_PALETTE.length];
  const c3 = GRADIENT_PALETTE[Math.abs(h1 >> 11) % GRADIENT_PALETTE.length];
  return {
    background: [
      `radial-gradient(62% 90% at 8% 15%, color-mix(in srgb, ${c1} 18%, transparent), transparent 72%)`,
      `radial-gradient(58% 85% at 92% 18%, color-mix(in srgb, ${c2} 16%, transparent), transparent 70%)`,
      `radial-gradient(68% 80% at 50% 100%, color-mix(in srgb, ${c3} 14%, transparent), transparent 74%)`,
      "var(--raised)",
    ].join(", "),
  };
}

function findPluginForCatalogApp(slug: string, plugins: Plugin[]): Plugin | undefined {
  const clean = slug.toLowerCase();
  return plugins.find(
    (p) =>
      p.key.replace(/^@/, "").toLowerCase() === clean ||
      p.key.toLowerCase() === clean ||
      p.name.toLowerCase() === clean,
  );
}

function appHealth(
  connector: MarketplaceConnectorState | undefined,
  plugin: Plugin | undefined,
  telegramRemotes?: TelegramRemoteDeployment[],
  slug?: string,
): { status: "connected" | "attention" | "off" | "idle"; reason?: string } {
  if (slug === "telegram" && telegramRemotes && telegramRemotes.length > 0) {
    if (telegramRemotes.some((r) => r.status === "running")) {
      return { status: "connected" };
    }
    if (telegramRemotes.some((r) => r.status === "attention")) {
      const bad = telegramRemotes.find((r) => r.status === "attention");
      return { status: "attention", reason: bad?.message || "Remote Telegram bot needs attention" };
    }
    return { status: "connected" };
  }
  const connReady = Boolean(connector?.ready);
  if (plugin) {
    if (!plugin.enabled) return { status: connReady ? "connected" : "off" };
    if (plugin.error || (plugin.status && plugin.status !== "ready")) {
      return { status: "attention", reason: plugin.error || plugin.status };
    }
    return { status: "connected" };
  }
  if (connReady) return { status: "connected" };
  return { status: "idle" };
}

export function MarketplaceModal({
  initialTab = "apps",
  initialSlug,
  initialConnect,
  onClose,
}: {
  initialTab?: Tab;
  initialSlug?: string;
  initialConnect?: boolean;
  onClose: () => void;
}) {
  const t = useT();
  const marketTick = useStore((s) => s.marketplaceTick);
  const infoModel = useStore((s) => s.info.model);

  const [catalog, setCatalog] = useState<MarketplaceCatalogResponse | null>(null);
  const [state, setState] = useState<MarketplaceStateResponse>({ connectors: [], plugins: [], skills: [], telegramRemotes: [] });
  const [loading, setLoading] = useState(true);
  const [errMsg, setErrMsg] = useState("");

  const [history, setHistory] = useState<Route[]>(() => {
    if (initialSlug) {
      if (initialTab === "skills") return [{ kind: "skill", slug: initialSlug }];
      return [{ kind: "app", slug: initialSlug }];
    }
    return [{ kind: "browse", tab: initialTab }];
  });

  const current = history[history.length - 1];
  const bodyRef = useRef<HTMLElement>(null);

  useLayoutEffect(() => {
    if (bodyRef.current) {
      bodyRef.current.scrollTop = 0;
    }
  }, [current]);

  const [appSearch, setAppSearch] = useState("");
  const [appFilter, setAppFilter] = useState<"all" | "connected">("all");
  const [skillSearch, setSkillSearch] = useState("");
  const [skillSource, setSkillSource] = useState<"catalog" | "installed">("catalog");
  const [skillCat, setSkillCat] = useState("");

  const [wizardTarget, setWizardTarget] = useState<{
    app?: MarketplaceApp;
    connector?: MarketplaceConnectorState;
    plugin?: Plugin;
    custom?: boolean;
    telegramMode?: "remote" | "local";
    prefillRemote?: TelegramRemoteDeployment;
  } | null>(null);

  const [confirmDisconnect, setConfirmDisconnect] = useState<{ id: string; name: string; key?: string; mode?: "connector" | "mcp" } | null>(null);
  const [confirmDeleteSkill, setConfirmDeleteSkill] = useState<string | null>(null);
  const [creatingSkill, setCreatingSkill] = useState(false);
  const [newSkillName, setNewSkillName] = useState("");
  const [newSkillCat, setNewSkillCat] = useState("productivity");
  const [newSkillDesc, setNewSkillDesc] = useState("");
  const [newSkillBody, setNewSkillBody] = useState("");

  const [busyKey, setBusyKey] = useState("");
  const [testFeedback, setTestFeedback] = useState<Record<string, { ok: boolean; message: string }>>({});

  const refreshAll = useCallback(async (withCatalog = false) => {
    try {
      const st = await server.marketplaceState();
      setState(st);
      if (withCatalog) {
        const cat = await server.marketplaceCatalog();
        setCatalog(cat);
      }
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshAll(true);
  }, [refreshAll]);

  useEffect(() => {
    if (marketTick > 0) void refreshAll(false);
  }, [marketTick, refreshAll]);

  const connectorById = useMemo(() => {
    const m = new Map<string, MarketplaceConnectorState>();
    for (const c of state.connectors || []) m.set(c.id, c);
    return m;
  }, [state.connectors]);

  const appBySlug = useMemo(() => {
    const m = new Map<string, MarketplaceApp>();
    for (const a of catalog?.apps || []) m.set(a.slug, a);
    return m;
  }, [catalog?.apps]);

  const installedSkillBySlug = useMemo(() => {
    const m = new Map<string, SkillView>();
    for (const s of state.skills || []) m.set(s.name.toLowerCase(), s);
    return m;
  }, [state.skills]);

  const catalogSkillBySlug = useMemo(() => {
    const m = new Map<string, MarketplaceSkillListing>();
    for (const s of catalog?.skills || []) m.set(s.slug, s);
    return m;
  }, [catalog?.skills]);

  // Honor optional initialConnect once catalog loads.
  useEffect(() => {
    if (!initialConnect || !initialSlug || !catalog || wizardTarget) return;
    const found = appBySlug.get(initialSlug);
    if (found) {
      setWizardTarget({
        app: found,
        connector: found.connectorId ? connectorById.get(found.connectorId) : undefined,
        plugin: findPluginForCatalogApp(found.slug, state.plugins || []),
      });
    }
  }, [initialConnect, initialSlug, catalog, appBySlug, connectorById, state.plugins, wizardTarget]);

  const navigate = useCallback((next: Route) => {
    setConfirmDisconnect(null);
    setConfirmDeleteSkill(null);
    if (next.kind === "browse") {
      setAppSearch("");
      setSkillSearch("");
      setSkillCat("");
    }
    setHistory((prev) => {
      if (next.kind === "browse") return [next];
      return [...prev, next];
    });
  }, []);

  const goBack = useCallback(() => {
    setConfirmDisconnect(null);
    setConfirmDeleteSkill(null);
    setHistory((prev) => (prev.length > 1 ? prev.slice(0, -1) : prev));
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (wizardTarget || confirmDisconnect || confirmDeleteSkill || creatingSkill) {
        if (creatingSkill) {
          e.preventDefault();
          e.stopPropagation();
          setCreatingSkill(false);
        } else if (confirmDisconnect) {
          e.preventDefault();
          e.stopPropagation();
          setConfirmDisconnect(null);
        } else if (confirmDeleteSkill) {
          e.preventDefault();
          e.stopPropagation();
          setConfirmDeleteSkill(null);
        }
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      if (history.length > 1) goBack();
      else onClose();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [wizardTarget, confirmDisconnect, confirmDeleteSkill, creatingSkill, history.length, goBack, onClose]);

  const yourApps = useMemo(() => {
    const apps = catalog?.apps || [];
    const items: { key: string; name: string; slug: string; custom?: boolean; hasIcon?: boolean; status: "connected" | "attention" | "off"; route: Route }[] = [];
    const matchedPluginKeys = new Set<string>();

    for (const a of apps) {
      const conn = a.connectorId ? connectorById.get(a.connectorId) : undefined;
      const plug = findPluginForCatalogApp(a.slug, state.plugins || []);
      if (plug) matchedPluginKeys.add(plug.key);
      const health = appHealth(conn, plug, state.telegramRemotes, a.slug);
      if (health.status !== "idle") {
        items.push({
          key: a.slug,
          name: a.name,
          slug: a.slug,
          hasIcon: a.hasIcon,
          status: health.status,
          route: { kind: "app", slug: a.slug },
        });
      }
    }

    for (const p of state.plugins || []) {
      if (matchedPluginKeys.has(p.key)) continue;
      const status: "connected" | "attention" | "off" = !p.enabled ? "off" : p.error || p.status !== "ready" ? "attention" : "connected";
      items.push({
        key: "custom:" + p.key,
        name: p.name,
        slug: p.name,
        custom: true,
        status,
        route: { kind: "custom", pluginKey: p.key },
      });
    }
    return items;
  }, [catalog?.apps, connectorById, state.plugins, state.telegramRemotes]);

  const activeTab: Tab = useMemo(() => {
    if (current.kind === "browse") return current.tab;
    if (current.kind === "skill") return "skills";
    return "apps";
  }, [current]);

  const openWizardForApp = (
    app: MarketplaceApp,
    opts?: { telegramMode?: "remote" | "local"; prefillRemote?: TelegramRemoteDeployment },
  ) => {
    setWizardTarget({
      app,
      connector: app.connectorId ? connectorById.get(app.connectorId) : undefined,
      plugin: findPluginForCatalogApp(app.slug, state.plugins || []),
      telegramMode: opts?.telegramMode,
      prefillRemote: opts?.prefillRemote,
    });
  };

  const handleTelegramRemoteAction = async (id: string, action: "check" | "restart" | "remove") => {
    setBusyKey(`tg-act:${action}:${id}`);
    setErrMsg("");
    try {
      const res = await server.marketplaceTelegramAction({ id, action });
      setState(res);
      if (action !== "remove" && res.message) {
        setTestFeedback((prev) => ({ ...prev, telegram: { ok: Boolean(res.ok), message: res.message || "" } }));
      }
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleTestApp = async (id: string, mode: "connector" | "mcp", key?: string) => {
    setBusyKey("test:" + id);
    try {
      const res = await server.marketplaceTestApp(id, { mode, key });
      setTestFeedback((prev) => ({ ...prev, [id]: { ok: Boolean(res.ok), message: res.message || "" } }));
      if (res.plugin) void refreshAll(false);
    } catch (e) {
      setTestFeedback((prev) => ({ ...prev, [id]: { ok: false, message: errorText(e) } }));
    } finally {
      setBusyKey("");
    }
  };

  const handleEnablePlugin = async (id: string, key: string, on: boolean) => {
    setBusyKey("enable:" + key);
    try {
      const res = await server.marketplaceEnableApp(id, { key, on });
      setState(res);
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleDisconnectConfirmed = async () => {
    if (!confirmDisconnect) return;
    setBusyKey("disc:" + confirmDisconnect.id);
    try {
      const res = await server.marketplaceDisconnectApp(confirmDisconnect.id, {
        mode: confirmDisconnect.mode,
        key: confirmDisconnect.key,
      });
      setState(res);
      setTestFeedback((prev) => {
        const next = { ...prev };
        delete next[confirmDisconnect.id];
        return next;
      });
      if (current.kind === "custom") navigate({ kind: "browse", tab: "apps" });
      setConfirmDisconnect(null);
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleInstallCatalogSkill = async (sk: MarketplaceSkillListing) => {
    setBusyKey("skill:" + sk.slug);
    try {
      const res = await server.marketplaceInstallSkill({ slug: sk.slug });
      setState(res);
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleToggleSkill = async (name: string, on: boolean) => {
    setBusyKey("skill-en:" + name);
    try {
      const res = await server.enableSkill(name, on);
      setState((prev) => ({ ...prev, skills: res.skills || prev.skills }));
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleDeleteSkillConfirmed = async (name: string) => {
    setBusyKey("skill-del:" + name);
    try {
      const res = await server.deleteSkill(name);
      setState((prev) => ({ ...prev, skills: res.skills || prev.skills }));
      setConfirmDeleteSkill(null);
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const handleCreateCustomSkill = async () => {
    if (!newSkillName.trim() || !newSkillBody.trim()) return;
    setBusyKey("skill-create");
    try {
      const res = await server.marketplaceInstallSkill({
        name: newSkillName.trim(),
        description: newSkillDesc.trim() || newSkillName.trim(),
        category: newSkillCat,
        instructions: newSkillBody.trim(),
      });
      setState(res);
      setCreatingSkill(false);
      setNewSkillName("");
      setNewSkillDesc("");
      setNewSkillBody("");
      setSkillSource("installed");
    } catch (e) {
      setErrMsg(errorText(e));
    } finally {
      setBusyKey("");
    }
  };

  const renderAppRow = (app: MarketplaceApp) => {
    const conn = app.connectorId ? connectorById.get(app.connectorId) : undefined;
    const plug = findPluginForCatalogApp(app.slug, state.plugins || []);
    const health = appHealth(conn, plug, state.telegramRemotes, app.slug);
    return (
      <li key={app.slug} className="mp-app-row">
        <button
          type="button"
          className="mp-app-row-hit"
          aria-label={app.name}
          onClick={() => navigate({ kind: "app", slug: app.slug })}
        />
        <AppMark slug={app.slug} name={app.name} hasIcon={app.hasIcon} size="md" />
        <div className="mp-app-row-copy">
          <div className="mp-app-name-row">
            <span className="mp-app-name">{app.name}</span>
            {app.verified && <Icon name="verified" size={13} className="mp-verified" />}
          </div>
          <span className="mp-app-tagline">{app.tagline}</span>
        </div>
        <div className="mp-app-act">
          {health.status === "connected" ? (
            <span className="mp-done-pill">
              <Icon name="check" size={13} />
              <span>{t("Connected")}</span>
            </span>
          ) : health.status === "off" ? (
            <span className="mp-done-pill off">{t("Off")}</span>
          ) : health.status === "attention" ? (
            <button type="button" className="btn sm" onClick={() => openWizardForApp(app)}>
              {t("Reconnect")}
            </button>
          ) : (
            <button type="button" className="btn sm" onClick={() => openWizardForApp(app)}>
              {t("Connect")}
            </button>
          )}
        </div>
      </li>
    );
  };

  const renderBreadcrumbs = () => {
    const rootLabel = activeTab === "apps" ? t("Apps") : t("Skills");
    const crumbs: { label: string; route?: Route }[] = [
      { label: t("Marketplace"), route: { kind: "browse", tab: activeTab } },
      { label: rootLabel, route: current.kind === "browse" ? undefined : { kind: "browse", tab: activeTab } },
    ];
    if (current.kind === "group") {
      crumbs.push({ label: t(CATEGORY_LABEL_MAP[current.category] || current.category) });
    } else if (current.kind === "app") {
      const a = appBySlug.get(current.slug);
      crumbs.push({ label: a?.name || current.slug });
    } else if (current.kind === "custom") {
      const p = (state.plugins || []).find((x) => x.key === current.pluginKey);
      crumbs.push({ label: p?.name || current.pluginKey });
    } else if (current.kind === "skill") {
      const sk = catalogSkillBySlug.get(current.slug);
      crumbs.push({ label: sk?.name || current.slug });
    }
    return (
      <nav className="mp-crumbs" aria-label="Breadcrumb">
        {crumbs.map((c, idx) => (
          <span key={idx} style={{ display: "inline-flex", alignItems: "center", gap: 6, minWidth: 0 }}>
            {idx > 0 && <span aria-hidden="true">/</span>}
            {c.route ? (
              <button type="button" className="mp-crumb-btn" onClick={() => navigate(c.route!)}>
                {c.label}
              </button>
            ) : (
              <span className="mp-crumb-cur">{c.label}</span>
            )}
          </span>
        ))}
      </nav>
    );
  };

  const renderAppsBrowse = () => {
    const apps = catalog?.apps || [];
    const query = appSearch.trim().toLowerCase();
    const filtered = apps.filter((a) => {
      if (appFilter === "connected") {
        const conn = a.connectorId ? connectorById.get(a.connectorId) : undefined;
        const plug = findPluginForCatalogApp(a.slug, state.plugins || []);
        if (appHealth(conn, plug, state.telegramRemotes, a.slug).status === "idle") return false;
      }
      if (!query) return true;
      return `${a.name} ${a.slug} ${a.tagline} ${a.description} ${a.category} ${a.creatorName}`.toLowerCase().includes(query);
    });

    return (
      <div className="mp-frame">
        <header className="mp-head">
          <div className="mp-head-copy">
            <h1>{t("Apps & Integrations")}</h1>
            <p>{t("Connect apps, MCP tool servers, and reusable skills.")}</p>
          </div>
          <div className="mp-toolbar">
            <label className="mp-search">
              <Icon name="search" size={14} />
              <input
                type="search"
                aria-label={t("Search apps…")}
                placeholder={t("Search apps…")}
                value={appSearch}
                onChange={(e) => setAppSearch(e.target.value)}
              />
              {appSearch && (
                <button type="button" className="icon-btn sm" aria-label={t("Clear")} onClick={() => setAppSearch("")}>
                  <Icon name="x" size={12} />
                </button>
              )}
            </label>
            <div className="mp-seg" role="tablist" aria-label="Filter apps">
              <button type="button" role="tab" aria-selected={appFilter === "all"} className={appFilter === "all" ? "on" : ""} onClick={() => setAppFilter("all")}>
                {t("All")} ({apps.length})
              </button>
              <button type="button" role="tab" aria-selected={appFilter === "connected"} className={appFilter === "connected" ? "on" : ""} onClick={() => setAppFilter("connected")}>
                {t("Connected")} ({yourApps.length})
              </button>
            </div>
            <button type="button" className="btn primary sm" onClick={() => setWizardTarget({ custom: true })}>
              <Icon name="plus" size={14} />
              <span>{t("Add custom MCP")}</span>
            </button>
          </div>
        </header>

        {loading && !catalog ? (
          <div className="empty-row">{t("Loading…")}</div>
        ) : query || appFilter === "connected" ? (
          filtered.length > 0 ? (
            <section className="mp-group" style={{ borderTop: 0, paddingTop: 0 }}>
              <ul className="mp-app-list">{filtered.slice(0, 120).map(renderAppRow)}</ul>
            </section>
          ) : (
            <div className="mp-empty">
              <Icon name="puzzle" size={28} />
              <h3>{t("Nothing matched your search")}</h3>
              <p>Try another keyword or connect a custom MCP server directly by URL or local command.</p>
              <div className="mp-empty-acts">
                <button
                  type="button"
                  className="btn sm"
                  onClick={() => {
                    setAppSearch("");
                    setAppFilter("all");
                  }}
                >
                  {t("Reset filters")}
                </button>
                <button type="button" className="btn primary sm" onClick={() => setWizardTarget({ custom: true })}>
                  <Icon name="plus" size={14} />
                  <span>{t("Add custom MCP")}</span>
                </button>
              </div>
            </div>
          )
        ) : (
          CATEGORY_ORDER.map((cat) => {
            const list = cat.id === "featured" ? apps.filter((a) => a.featured) : apps.filter((a) => (a.category || "other") === cat.id);
            if (!list.length) return null;
            const preview = list.slice(0, PREVIEW_LIMIT);
            return (
              <section key={cat.id} className="mp-group">
                <div className="mp-group-head">
                  <h2 className="mp-group-title">
                    <span>{t(cat.label)}</span>
                    <span className="mp-group-count">{list.length}</span>
                  </h2>
                  {list.length > PREVIEW_LIMIT && (
                    <button type="button" className="mp-see-all" onClick={() => navigate({ kind: "group", category: cat.id })}>
                      <span>{t("See all")}</span>
                      <Icon name="right" size={13} />
                    </button>
                  )}
                </div>
                <ul className="mp-app-list">{preview.map(renderAppRow)}</ul>
              </section>
            );
          })
        )}
      </div>
    );
  };

  const renderCategoryGroup = (catId: string) => {
    const apps = catalog?.apps || [];
    const label = CATEGORY_LABEL_MAP[catId] || catId;
    const list = catId === "featured" ? apps.filter((a) => a.featured) : apps.filter((a) => (a.category || "other") === catId);
    const query = appSearch.trim().toLowerCase();
    const shown = query
      ? list.filter((a) => `${a.name} ${a.tagline} ${a.description} ${a.creatorName}`.toLowerCase().includes(query))
      : list;

    return (
      <div className="mp-frame">
        <header className="mp-head">
          <div className="mp-head-copy">
            <h1>
              {t(label)} <span className="mp-group-count">({shown.length})</span>
            </h1>
          </div>
          <div className="mp-toolbar">
            <label className="mp-search">
              <Icon name="search" size={14} />
              <input type="search" placeholder={t("Search apps…")} value={appSearch} onChange={(e) => setAppSearch(e.target.value)} />
            </label>
          </div>
        </header>
        <ul className="mp-app-list">{shown.map(renderAppRow)}</ul>
      </div>
    );
  };

  const renderAppDetail = (slug: string) => {
    const app = appBySlug.get(slug);
    if (!app) {
      return (
        <div className="mp-frame">
          <div className="mp-empty">
            <h3>App not found</h3>
            <button type="button" className="btn sm" onClick={() => navigate({ kind: "browse", tab: "apps" })}>
              Back to Apps
            </button>
          </div>
        </div>
      );
    }

    const conn = app.connectorId ? connectorById.get(app.connectorId) : undefined;
    const plug = findPluginForCatalogApp(app.slug, state.plugins || []);
    const isTelegram = app.slug === "telegram";
    const tgRemotes = state.telegramRemotes || [];
    const health = appHealth(conn, plug, tgRemotes, app.slug);
    const testRes = testFeedback[app.slug];
    const isTesting = busyKey === "test:" + app.slug;

    return (
      <div className="mp-frame mp-detail">
        <header className="mp-detail-head">
          <AppMark slug={app.slug} name={app.name} hasIcon={app.hasIcon} size="lg" />
          <div className="mp-detail-copy">
            <div className="mp-detail-title">
              <h2>{app.name}</h2>
              {app.verified && <Icon name="verified" size={15} className="mp-verified" />}
              <span className={`mp-status-badge ${health.status}`}>
                <span className="mp-status-dot" />
                <span>
                  {health.status === "connected"
                    ? t("Connected")
                    : health.status === "attention"
                      ? t("Needs attention")
                      : health.status === "off"
                        ? t("Off")
                        : t("Not set up")}
                </span>
              </span>
            </div>
            <div className="mp-detail-sub">
              {app.creatorName}
              {app.category ? ` · ${t(CATEGORY_LABEL_MAP[app.category] || app.category)}` : ""}
              {app.version ? ` · v${app.version}` : ""}
            </div>
          </div>
          <div className="mp-detail-actions">
            {((conn && conn.fields.some((f) => f.set)) || plug) && (
              <button
                type="button"
                className="btn sm"
                disabled={isTesting}
                onClick={() => void handleTestApp(app.slug, plug ? "mcp" : "connector", plug?.key)}
              >
                {isTesting ? t("Testing…") : t("Test connection")}
              </button>
            )}
            {isTelegram ? (
              <button type="button" className="btn primary sm" onClick={() => openWizardForApp(app, { telegramMode: "remote" })}>
                <Icon name="server" size={13} />
                <span>{t("Deploy to server")}</span>
              </button>
            ) : (
              <button type="button" className="btn primary sm" onClick={() => openWizardForApp(app)}>
                {health.status === "idle" ? t("Connect") : health.status === "attention" ? t("Reconnect") : t("Configure")}
              </button>
            )}
          </div>
        </header>

        {health.reason && (
          <div className="mp-banner warn" role="alert" dir="auto">
            <Icon name="alert" size={15} />
            <span>{health.reason}</span>
          </div>
        )}

        {testRes && (
          <div className={`mp-banner ${testRes.ok ? "ok" : "bad"}`} role="status" dir="auto">
            <Icon name={testRes.ok ? "check" : "alert"} size={15} />
            <span>{testRes.message}</span>
          </div>
        )}

        {app.prompts && app.prompts.length > 0 && (
          <section className="mp-section">
            <h3 className="mp-section-title">{t("Try asking")}</h3>
            <div className="mp-try-card" style={seedGradientStyle(app.slug)}>
              <div className="mp-try-list">
                {app.prompts.map((pr) => (
                  <button
                    key={pr.id}
                    type="button"
                    className="mp-try-item"
                    onClick={() => useMarketplacePrompt(pr.text)}
                  >
                    <span className="mp-try-copy">
                      <span className="mp-try-chip">
                        <AppMark slug={app.slug} name={app.name} hasIcon={app.hasIcon} size="xs" />
                        <span>{app.name}</span>
                      </span>
                      <span>{pr.text}</span>
                    </span>
                    <Icon name="arrowRight" size={14} />
                  </button>
                ))}
              </div>
            </div>
          </section>
        )}

        {isTelegram ? (
          <>
            <section className="mp-section">
              <div className="mp-group-head">
                <h3 className="mp-section-title">{t("Bots & Remote Servers")}</h3>
                <button type="button" className="btn sm" onClick={() => openWizardForApp(app, { telegramMode: "remote" })}>
                  <Icon name="plus" size={13} />
                  <span>{t("Deploy to server")}</span>
                </button>
              </div>
              <div className="mp-card">
                {tgRemotes.length === 0 ? (
                  <div className="mp-card-row">
                    <div>
                      <div className="name">Run Telegram 24/7 on a remote Linux server</div>
                      <div className="meta">
                        Connect over SSH to automatically install Macron, configure your bot token, and start the persistent Telegram bot daemon.
                      </div>
                    </div>
                    <button type="button" className="btn primary sm" onClick={() => openWizardForApp(app, { telegramMode: "remote" })}>
                      {t("Deploy to server")}
                    </button>
                  </div>
                ) : (
                  tgRemotes.map((rem, idx) => (
                    <div
                      key={rem.id}
                      className="mp-card-row"
                      style={idx > 0 ? { borderTop: "1px solid var(--line)" } : undefined}
                    >
                      <div className="mp-orch-left" style={{ minWidth: 0 }}>
                        <AppMark slug="telegram" name={rem.botUsername || rem.name} size="sm" />
                        <div style={{ minWidth: 0 }}>
                          <div className="mp-detail-title" style={{ gap: 7 }}>
                            <span className="name" dir="ltr">
                              {rem.botUsername ? `@${rem.botUsername}` : rem.name}
                            </span>
                            <span className={`mp-status-badge ${rem.status === "attention" ? "attention" : "connected"}`}>
                              <span className="mp-status-dot" />
                              <span>
                                {rem.status === "running"
                                  ? t("Running")
                                  : rem.status === "installed"
                                    ? t("Installed")
                                    : t("Needs attention")}
                              </span>
                            </span>
                          </div>
                          <div className="meta" dir="ltr" style={{ overflowWrap: "anywhere" }}>
                            {rem.user}@{rem.host}
                            {rem.port && rem.port !== 22 ? `:${rem.port}` : ""}
                            {rem.service ? ` · ${rem.service}` : ""}
                            {rem.version ? ` · ${rem.version}` : ""}
                            {rem.message ? ` · ${rem.message}` : ""}
                          </div>
                        </div>
                      </div>
                      <div className="mp-remote-actions">
                        <button
                          type="button"
                          className="btn sm"
                          disabled={busyKey === `tg-act:check:${rem.id}`}
                          onClick={() => void handleTelegramRemoteAction(rem.id, "check")}
                        >
                          {t("Check status")}
                        </button>
                        <button
                          type="button"
                          className="btn sm"
                          disabled={busyKey === `tg-act:restart:${rem.id}`}
                          onClick={() => void handleTelegramRemoteAction(rem.id, "restart")}
                        >
                          {t("Restart bot")}
                        </button>
                        <button
                          type="button"
                          className="btn sm"
                          onClick={() => openWizardForApp(app, { telegramMode: "remote", prefillRemote: rem })}
                        >
                          {t("Redeploy")}
                        </button>
                        <button
                          type="button"
                          className="icon-btn sm"
                          title={t("Remove")}
                          aria-label={t("Remove")}
                          disabled={busyKey === `tg-act:remove:${rem.id}`}
                          onClick={() => void handleTelegramRemoteAction(rem.id, "remove")}
                        >
                          <Icon name="trash" size={13} />
                        </button>
                      </div>
                    </div>
                  ))
                )}
                {conn && conn.ready && (
                  <div className="mp-card-row" style={{ borderTop: "1px solid var(--line)" }}>
                    <div>
                      <div className="name">{t("Local computer")}</div>
                      <div className="meta">
                        {conn.fields.filter((f) => f.set).length} / {conn.fields.length} credentials configured locally
                      </div>
                    </div>
                    <button type="button" className="btn sm" onClick={() => openWizardForApp(app, { telegramMode: "local" })}>
                      {t("Configure")}
                    </button>
                  </div>
                )}
              </div>
            </section>

            <section className="mp-section">
              <h3 className="mp-section-title">{t("Workspace Assistant")}</h3>
              <div className="mp-card mp-orch-row">
                <div className="mp-orch-left">
                  <StarBuddy size="sm" interactive />
                  <div style={{ minWidth: 0 }}>
                    <div className="name">Macron Assistant</div>
                    <div className="meta" dir="auto">
                      Handles incoming Telegram messages{infoModel ? ` · ${infoModel}` : ""}
                    </div>
                  </div>
                </div>
                <button
                  type="button"
                  className="btn sm"
                  onClick={() => {
                    onClose();
                    openSettings("soul");
                  }}
                >
                  {t("Configure SOUL")}
                </button>
              </div>
            </section>
          </>
        ) : (
          (conn || plug || app.server) && (
            <section className="mp-section">
              <h3 className="mp-section-title">{t("Connection")}</h3>
              <div className="mp-card">
                {conn && (
                  <div className="mp-card-row">
                    <div>
                      <div className="name">{t("Native integration")}</div>
                      <div className="meta">
                        {conn.fields.filter((f) => f.set).length} / {conn.fields.length} credentials configured
                        {conn.restart ? ` · ${t("Restart Macron after changing these credentials to reload channels.")}` : ""}
                      </div>
                    </div>
                    <button type="button" className="btn sm" onClick={() => openWizardForApp(app)}>
                      {conn.ready ? t("Configure") : t("Connect")}
                    </button>
                  </div>
                )}
                {(plug || app.server) && (
                  <div className="mp-card-row">
                    <div style={{ minWidth: 0 }}>
                      <div className="name">{app.server?.transport === "stdio" ? "Local MCP (STDIO)" : "Remote MCP (HTTP)"}</div>
                      <div className="meta mono" dir="ltr" style={{ overflowWrap: "anywhere" }}>
                        {plug?.target || app.server?.url || `${app.server?.command || ""} ${(app.server?.args || []).join(" ")}`.trim()}
                      </div>
                    </div>
                    {plug && (
                      <button
                        type="button"
                        role="switch"
                        aria-label={app.name}
                        aria-checked={plug.enabled}
                        disabled={busyKey === "enable:" + plug.key}
                        className={"switch" + (plug.enabled ? " on" : "")}
                        onClick={() => void handleEnablePlugin(app.slug, plug.key, !plug.enabled)}
                      >
                        <span />
                      </button>
                    )}
                  </div>
                )}
                {plug && plug.tools && plug.tools.length > 0 && (
                  <div className="mp-card-pad" style={{ borderTop: "1px solid var(--line)" }}>
                    <div className="meta">
                      {t("Tools")} ({plug.tools.length})
                    </div>
                    <div className="mp-tool-chips" dir="ltr">
                      {plug.tools.map((toolName) => (
                        <span key={toolName} className="mp-tool-chip">
                          {toolName}
                        </span>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </section>
          )
        )}

        <section className="mp-section">
          <h3 className="mp-section-title">{t("Information")}</h3>
          <div className="mp-card mp-card-pad">
            <p style={{ margin: 0, fontSize: 13.5, lineHeight: 1.6, color: "var(--text-2)" }}>{app.description}</p>
            <dl className="mp-info-dl">
              <dt>{t("Developer")}</dt>
              <dd>{app.creatorName}</dd>
              <dt>{t("Type")}</dt>
              <dd>
                {app.kind === "connector"
                  ? t("Native integration")
                  : app.kind === "hybrid"
                    ? t("MCP + Native integration")
                    : t("MCP integration")}
              </dd>
              {app.category && (
                <>
                  <dt>{t("Category")}</dt>
                  <dd>{t(CATEGORY_LABEL_MAP[app.category] || app.category)}</dd>
                </>
              )}
              {app.version && (
                <>
                  <dt>{t("Version")}</dt>
                  <dd dir="ltr">{app.version}</dd>
                </>
              )}
              {app.websiteUrl && (
                <>
                  <dt>{t("Website")}</dt>
                  <dd dir="ltr">
                    <a className="mp-ext-link" href={app.websiteUrl} target="_blank" rel="noreferrer">
                      <span>{app.websiteUrl}</span>
                      <Icon name="external" size={12} />
                    </a>
                  </dd>
                </>
              )}
              {app.docsUrl && (
                <>
                  <dt>{t("Documentation")}</dt>
                  <dd dir="ltr">
                    <a className="mp-ext-link" href={app.docsUrl} target="_blank" rel="noreferrer">
                      <span>{app.docsUrl}</span>
                      <Icon name="external" size={12} />
                    </a>
                  </dd>
                </>
              )}
              {app.privacyPolicyUrl && (
                <>
                  <dt>{t("Privacy policy")}</dt>
                  <dd dir="ltr">
                    <a className="mp-ext-link" href={app.privacyPolicyUrl} target="_blank" rel="noreferrer">
                      <span>{app.privacyPolicyUrl}</span>
                      <Icon name="external" size={12} />
                    </a>
                  </dd>
                </>
              )}
              {app.termsUrl && (
                <>
                  <dt>{t("Terms")}</dt>
                  <dd dir="ltr">
                    <a className="mp-ext-link" href={app.termsUrl} target="_blank" rel="noreferrer">
                      <span>{app.termsUrl}</span>
                      <Icon name="external" size={12} />
                    </a>
                  </dd>
                </>
              )}
            </dl>
          </div>
        </section>

        {((conn && conn.fields.some((f) => f.set)) || (plug && plug.removable)) && (
          <section className="mp-section">
            <h3 className="mp-section-title">{t("Danger zone")}</h3>
            <div className="mp-card">
              <div className="mp-card-row">
                <div>
                  <div className="name">{t("Disconnect this app")}</div>
                  <div className="meta">{t("Removes saved credentials or disconnects the MCP server from Macron.")}</div>
                </div>
                <button
                  type="button"
                  className="btn danger sm"
                  onClick={() =>
                    setConfirmDisconnect({
                      id: app.slug,
                      name: app.name,
                      key: plug?.key,
                    })
                  }
                >
                  {t("Disconnect")}
                </button>
              </div>
            </div>
          </section>
        )}
      </div>
    );
  };

  const renderCustomServerDetail = (pluginKey: string) => {
    const plug = (state.plugins || []).find((p) => p.key === pluginKey);
    if (!plug) {
      return (
        <div className="mp-frame">
          <div className="mp-empty">
            <h3>Server not found</h3>
            <button type="button" className="btn sm" onClick={() => navigate({ kind: "browse", tab: "apps" })}>
              Back to Apps
            </button>
          </div>
        </div>
      );
    }
    const status = !plug.enabled ? "off" : plug.error || plug.status !== "ready" ? "attention" : "connected";
    const testRes = testFeedback[plug.key];

    return (
      <div className="mp-frame mp-detail">
        <header className="mp-detail-head">
          <AppMark slug={plug.name} name={plug.name} size="lg" custom />
          <div className="mp-detail-copy">
            <div className="mp-detail-title">
              <h2>{plug.name}</h2>
              <span className={`mp-status-badge ${status}`}>
                <span className="mp-status-dot" />
                <span>{status === "connected" ? t("Connected") : status === "attention" ? t("Needs attention") : t("Off")}</span>
              </span>
            </div>
            <div className="mp-detail-sub">{plug.kind === "mcp" ? t("MCP integration") : "Plugin"} · {plug.source}</div>
          </div>
          <div className="mp-detail-actions">
            <button
              type="button"
              className="btn sm"
              disabled={busyKey === "test:" + plug.key}
              onClick={() => void handleTestApp(plug.name, "mcp", plug.key)}
            >
              {t("Test connection")}
            </button>
            <button
              type="button"
              className="btn primary sm"
              onClick={() => setWizardTarget({ custom: true, plugin: plug })}
            >
              {t("Configure")}
            </button>
          </div>
        </header>

        {plug.error && (
          <div className="mp-banner warn" role="alert" dir="auto">
            <Icon name="alert" size={15} />
            <span>{plug.error}</span>
          </div>
        )}
        {testRes && (
          <div className={`mp-banner ${testRes.ok ? "ok" : "bad"}`} dir="auto">
            <Icon name={testRes.ok ? "check" : "alert"} size={15} />
            <span>{testRes.message}</span>
          </div>
        )}

        <section className="mp-section">
          <h3 className="mp-section-title">{t("Connection")}</h3>
          <div className="mp-card">
            <div className="mp-card-row">
              <div style={{ minWidth: 0 }}>
                <div className="name">Target</div>
                <div className="meta mono" dir="ltr" style={{ overflowWrap: "anywhere" }}>
                  {plug.target}
                </div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={plug.enabled}
                className={"switch" + (plug.enabled ? " on" : "")}
                onClick={() => void handleEnablePlugin(plug.name, plug.key, !plug.enabled)}
              >
                <span />
              </button>
            </div>
            {plug.tools && plug.tools.length > 0 && (
              <div className="mp-card-pad" style={{ borderTop: "1px solid var(--line)" }}>
                <div className="meta">
                  {t("Tools")} ({plug.tools.length})
                </div>
                <div className="mp-tool-chips" dir="ltr">
                  {plug.tools.map((tn) => (
                    <span key={tn} className="mp-tool-chip">
                      {tn}
                    </span>
                  ))}
                </div>
              </div>
            )}
          </div>
        </section>

        {plug.removable && (
          <section className="mp-section">
            <h3 className="mp-section-title">{t("Danger zone")}</h3>
            <div className="mp-card">
              <div className="mp-card-row">
                <div>
                  <div className="name">{t("Disconnect this app")}</div>
                  <div className="meta">{t("Removes saved credentials or disconnects the MCP server from Macron.")}</div>
                </div>
                <button
                  type="button"
                  className="btn danger sm"
                  onClick={() => setConfirmDisconnect({ id: plug.name, name: plug.name, key: plug.key, mode: "mcp" })}
                >
                  {t("Disconnect")}
                </button>
              </div>
            </div>
          </section>
        )}
      </div>
    );
  };

  const renderSkillsBrowse = () => {
    const catalogSkills = catalog?.skills || [];
    const installed = state.skills || [];
    const query = skillSearch.trim().toLowerCase();

    const filteredCatalog = catalogSkills.filter((s) => {
      if (skillCat && s.category !== skillCat) return false;
      if (!query) return true;
      return `${s.name} ${s.slug} ${s.description} ${s.category} ${s.creatorName}`.toLowerCase().includes(query);
    });

    const filteredInstalled = installed.filter((s) => {
      if (skillCat && s.category !== skillCat) return false;
      if (!query) return true;
      return `${s.name} ${s.description} ${s.category}`.toLowerCase().includes(query);
    });

    const featured = catalogSkills.filter((s) => s.featured);
    const skillCats = Array.from(
      new Set(
        skillSource === "installed"
          ? installed.map((s) => s.category).filter(Boolean)
          : catalogSkills.map((s) => s.category).filter(Boolean),
      ),
    );

    return (
      <div className="mp-frame">
        <header className="mp-head">
          <div className="mp-head-copy">
            <h1>{t("Skills")}</h1>
            <p>Install curated playbooks and structured workflows, or write custom SKILL.md modules.</p>
          </div>
          <div className="mp-toolbar">
            <label className="mp-search">
              <Icon name="search" size={14} />
              <input type="search" aria-label={t("Search skills…")} placeholder={t("Search skills…")} value={skillSearch} onChange={(e) => setSkillSearch(e.target.value)} />
            </label>
            <div className="mp-seg" role="tablist">
              <button
                type="button"
                role="tab"
                aria-selected={skillSource === "catalog"}
                className={skillSource === "catalog" ? "on" : ""}
                onClick={() => {
                  setSkillSource("catalog");
                  setSkillCat("");
                }}
              >
                {t("Catalog")} ({catalogSkills.length})
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={skillSource === "installed"}
                className={skillSource === "installed" ? "on" : ""}
                onClick={() => {
                  setSkillSource("installed");
                  setSkillCat("");
                }}
              >
                {t("Installed")} ({installed.length})
              </button>
            </div>
            <button type="button" className="btn primary sm" onClick={() => setCreatingSkill(true)}>
              <Icon name="plus" size={14} />
              <span>{t("Create custom skill")}</span>
            </button>
          </div>
          <div className="stg-chip-row">
            <button type="button" className={"chip" + (!skillCat ? " on" : "")} onClick={() => setSkillCat("")}>
              {t("All")}
            </button>
            {skillCats.map((c) => (
              <button key={c} type="button" className={"chip" + (skillCat === c ? " on" : "")} onClick={() => setSkillCat(c === skillCat ? "" : c)}>
                {t(CATEGORY_LABEL_MAP[c] || c)}
              </button>
            ))}
          </div>
        </header>

        {skillSource === "catalog" ? (
          <>
            {!query && !skillCat && featured.length > 0 && (
              <section className="mp-section">
                <h2 className="mp-group-title">{t("Featured")}</h2>
                <div className="mp-grid-cards">
                  {featured.map((sk) => {
                    const inst = installedSkillBySlug.get(sk.slug);
                    return (
                      <div key={sk.slug} className="mp-grid-card">
                        <button type="button" className="mp-app-row-hit" aria-label={sk.name} onClick={() => navigate({ kind: "skill", slug: sk.slug })} />
                        <div className="mp-grid-card-head">
                          <AppMark slug={sk.slug} name={sk.name} size="sm" />
                          <div style={{ minWidth: 0, flex: 1 }}>
                            <div className="mp-app-name-row">
                              <span className="mp-app-name">{sk.name}</span>
                              <Icon name="verified" size={13} className="mp-verified" />
                            </div>
                            <span className="meta">by {sk.creatorName}</span>
                          </div>
                        </div>
                        <p className="mp-grid-card-desc">{sk.description}</p>
                        <div className="mp-grid-card-foot" style={{ position: "relative", zIndex: 2 }}>
                          <span>{sk.installs.toLocaleString()} installs</span>
                          {inst ? (
                            <span className="mp-done-pill">
                              <Icon name="check" size={13} />
                              <span>{t("Installed")}</span>
                            </span>
                          ) : (
                            <button
                              type="button"
                              className="btn sm"
                              disabled={busyKey === "skill:" + sk.slug}
                              onClick={() => void handleInstallCatalogSkill(sk)}
                            >
                              {t("Install")}
                            </button>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}

            <section className="mp-group" style={{ borderTop: !query && !skillCat ? "1px solid var(--line)" : 0, paddingTop: !query && !skillCat ? 16 : 0 }}>
              <ul className="mp-app-list">
                {filteredCatalog.map((sk) => {
                  const inst = installedSkillBySlug.get(sk.slug);
                  return (
                    <li key={sk.slug} className="mp-app-row">
                      <button type="button" className="mp-app-row-hit" aria-label={sk.name} onClick={() => navigate({ kind: "skill", slug: sk.slug })} />
                      <AppMark slug={sk.slug} name={sk.name} size="md" />
                      <div className="mp-app-row-copy">
                        <div className="mp-app-name-row">
                          <span className="mp-app-name">{sk.name}</span>
                          <Icon name="verified" size={13} className="mp-verified" />
                        </div>
                        <span className="mp-app-tagline">{sk.description}</span>
                      </div>
                      <div className="mp-app-act">
                        {inst ? (
                          <button
                            type="button"
                            role="switch"
                            aria-label={inst.name}
                            aria-checked={inst.enabled}
                            className={"switch" + (inst.enabled ? " on" : "")}
                            onClick={() => void handleToggleSkill(inst.name, !inst.enabled)}
                          >
                            <span />
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="btn sm"
                            disabled={busyKey === "skill:" + sk.slug}
                            onClick={() => void handleInstallCatalogSkill(sk)}
                          >
                            {t("Install")}
                          </button>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            </section>
          </>
        ) : (
          <div className="mp-card">
            {filteredInstalled.length === 0 && <div className="empty-row">No skills installed yet. Browse the catalog or create a custom skill.</div>}
            {filteredInstalled.map((sk) => (
              <div key={sk.name} className="mp-card-row">
                <div style={{ minWidth: 0, flex: 1 }}>
                  <div className="mp-app-name-row">
                    <button type="button" className="mp-crumb-btn" style={{ padding: 0, color: "var(--text)", fontWeight: 500 }} onClick={() => navigate({ kind: "skill", slug: sk.name })}>
                      {sk.name}
                    </button>
                    {sk.category && <span className="mp-tool-chip">{sk.category}</span>}
                  </div>
                  <div className="meta">{sk.description}</div>
                </div>
                <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <button
                    type="button"
                    role="switch"
                    aria-label={sk.name}
                    aria-checked={sk.enabled}
                    className={"switch" + (sk.enabled ? " on" : "")}
                    onClick={() => void handleToggleSkill(sk.name, !sk.enabled)}
                  >
                    <span />
                  </button>
                  <button
                    type="button"
                    className="icon-btn sm"
                    aria-label={t("Remove")}
                    onClick={() => setConfirmDeleteSkill(sk.name)}
                  >
                    <Icon name="trash" size={13} />
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    );
  };

  const renderSkillDetail = (slug: string) => {
    const listing = catalogSkillBySlug.get(slug);
    const installed = installedSkillBySlug.get(slug.toLowerCase());
    const name = listing?.name || installed?.name || slug;
    const desc = listing?.description || installed?.description || "";
    const cat = listing?.category || installed?.category || "other";

    return (
      <div className="mp-frame mp-detail">
        <header className="mp-detail-head">
          <AppMark slug={slug} name={name} size="lg" />
          <div className="mp-detail-copy">
            <div className="mp-detail-title">
              <h2>{name}</h2>
              {listing && <Icon name="verified" size={15} className="mp-verified" />}
              <span className={`mp-status-badge ${installed ? (installed.enabled ? "connected" : "off") : "idle"}`}>
                <span className="mp-status-dot" />
                <span>{installed ? (installed.enabled ? t("Installed") : t("Off")) : "Available"}</span>
              </span>
            </div>
            <div className="mp-detail-sub">
              {listing ? `by ${listing.creatorName} · ` : ""}
              {t(CATEGORY_LABEL_MAP[cat] || cat)}
            </div>
          </div>
          <div className="mp-detail-actions">
            {installed ? (
              <button
                type="button"
                role="switch"
                aria-label={installed.name}
                aria-checked={installed.enabled}
                className={"switch" + (installed.enabled ? " on" : "")}
                onClick={() => void handleToggleSkill(installed.name, !installed.enabled)}
              >
                <span />
              </button>
            ) : (
              listing && (
                <button
                  type="button"
                  className="btn primary sm"
                  disabled={busyKey === "skill:" + listing.slug}
                  onClick={() => void handleInstallCatalogSkill(listing)}
                >
                  {t("Install")}
                </button>
              )
            )}
          </div>
        </header>

        {listing?.prompt && (
          <section className="mp-section">
            <h3 className="mp-section-title">{t("Try asking")}</h3>
            <div className="mp-try-list">
              <button type="button" className="mp-try-item" onClick={() => useMarketplacePrompt(listing.prompt!)}>
                <span>“{listing.prompt}”</span>
                <Icon name="arrowRight" size={14} />
              </button>
            </div>
          </section>
        )}

        <section className="mp-section">
          <h3 className="mp-section-title">{t("Instructions")}</h3>
          <div className="mp-card mp-card-pad">
            <p style={{ margin: 0, fontSize: 13.5, lineHeight: 1.55, color: "var(--text-2)" }}>{desc}</p>
            {listing?.instructions && <pre className="mp-skill-body-pre">{listing.instructions}</pre>}
          </div>
        </section>

        {installed && (
          <section className="mp-section">
            <h3 className="mp-section-title">{t("Danger zone")}</h3>
            <div className="mp-card">
              <div className="mp-card-row">
                <div>
                  <div className="name">Uninstall skill</div>
                  <div className="meta">Deletes {installed.name} from your local skills folder.</div>
                </div>
                <button type="button" className="btn danger sm" onClick={() => setConfirmDeleteSkill(installed.name)}>
                  {t("Remove")}
                </button>
              </div>
            </div>
          </section>
        )}
      </div>
    );
  };

  return (
    <div
      className="mp-screen"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !wizardTarget && !confirmDisconnect && !confirmDeleteSkill && !creatingSkill) {
          onClose();
        }
      }}
    >
      <div className="mp-modal" role="dialog" aria-modal="true" aria-label={t("Marketplace")}>
        <header className="mp-topbar">
          <div className="mp-topbar-left">
            {history.length > 1 && (
              <button type="button" className="icon-btn sm mp-back-icon" aria-label={t("Back")} onClick={goBack}>
                <Icon name="arrowLeft" size={14} />
              </button>
            )}
            {renderBreadcrumbs()}
          </div>
          <button type="button" className="icon-btn sm" title="Close (Esc)" aria-label={t("Close")} onClick={onClose}>
            <Icon name="x" size={15} />
          </button>
        </header>

        <nav className="mp-nav" aria-label={t("Marketplace")}>
          <h2 className="mp-nav-title">{t("Marketplace")}</h2>
          <button
            type="button"
            className={"mp-nav-item" + (activeTab === "apps" ? " on" : "")}
            onClick={() => navigate({ kind: "browse", tab: "apps" })}
          >
            <Icon name="puzzle" size={15} />
            <span className="mp-nav-name">{t("Apps")}</span>
            <span className="mp-nav-count">{catalog?.apps?.length || 0}</span>
          </button>
          <button
            type="button"
            className={"mp-nav-item" + (activeTab === "skills" ? " on" : "")}
            onClick={() => navigate({ kind: "browse", tab: "skills" })}
          >
            <Icon name="book" size={15} />
            <span className="mp-nav-name">{t("Skills")}</span>
            <span className="mp-nav-count">{catalog?.skills?.length || 0}</span>
          </button>

          {yourApps.length > 0 && (
            <>
              <div className="mp-nav-section">{t("Your Apps")}</div>
              {yourApps.map((item) => {
                const isSelected =
                  (current.kind === "app" && current.slug === item.slug) ||
                  (current.kind === "custom" && "plugin:" + current.pluginKey === "plugin:" + item.key.replace(/^custom:/, ""));
                return (
                  <button
                    key={item.key}
                    type="button"
                    className={"mp-nav-item" + (isSelected ? " on" : "") + (item.status === "off" ? " off" : "")}
                    onClick={() => navigate(item.route)}
                  >
                    <AppMark slug={item.slug} name={item.name} hasIcon={item.hasIcon} size="xs" custom={item.custom} />
                    <span className="mp-nav-name">{item.name}</span>
                    {item.status === "off" && <span className="mp-nav-tag">{t("Off")}</span>}
                    {item.status === "attention" && <Icon name="alert" size={13} className="mp-nav-warn" />}
                  </button>
                );
              })}
            </>
          )}
        </nav>

        <main className="mp-body" ref={bodyRef}>
          {errMsg && (
            <div style={{ padding: "12px 28px 0" }}>
              <div className="mp-banner bad" role="alert">
                <Icon name="alert" size={14} />
                <span className="grow">{errMsg}</span>
                <button type="button" className="icon-btn sm" aria-label={t("Dismiss")} onClick={() => setErrMsg("")}>
                  <Icon name="x" size={12} />
                </button>
              </div>
            </div>
          )}

          {current.kind === "browse" && current.tab === "apps" && renderAppsBrowse()}
          {current.kind === "browse" && current.tab === "skills" && renderSkillsBrowse()}
          {current.kind === "group" && renderCategoryGroup(current.category)}
          {current.kind === "app" && renderAppDetail(current.slug)}
          {current.kind === "custom" && renderCustomServerDetail(current.pluginKey)}
          {current.kind === "skill" && renderSkillDetail(current.slug)}
        </main>
      </div>

      {wizardTarget && (
        <McpConnectModal
          app={wizardTarget.app}
          connector={wizardTarget.connector}
          plugin={wizardTarget.plugin}
          custom={wizardTarget.custom}
          telegramMode={wizardTarget.telegramMode}
          prefillRemote={wizardTarget.prefillRemote}
          onClose={() => setWizardTarget(null)}
          onUpdated={(res) => setState(res)}
        />
      )}

      {confirmDisconnect && (
        <div className="mp-wiz-backdrop" onMouseDown={(e) => e.target === e.currentTarget && setConfirmDisconnect(null)}>
          <section className="mp-wiz-dialog" role="alertdialog" aria-modal="true" style={{ width: "min(400px, calc(100vw - 32px))", padding: 24, gap: 14 }}>
            <h2 style={{ margin: 0, fontSize: 16 }}>{t("Disconnect this app")}</h2>
            <p style={{ margin: 0, fontSize: 13.5, color: "var(--dim)" }}>
              {t("Are you sure you want to disconnect")} <strong>{confirmDisconnect.name}</strong>?{" "}
              {t("Removes saved credentials or disconnects the MCP server from Macron.")}
            </p>
            <div className="mp-wiz-foot-right">
              <button type="button" className="btn sm" onClick={() => setConfirmDisconnect(null)}>
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="btn primary sm"
                style={{ background: "var(--fail)", borderColor: "var(--fail)" }}
                disabled={busyKey.startsWith("disc:")}
                onClick={() => void handleDisconnectConfirmed()}
              >
                {t("Disconnect")}
              </button>
            </div>
          </section>
        </div>
      )}

      {confirmDeleteSkill && (
        <div className="mp-wiz-backdrop" onMouseDown={(e) => e.target === e.currentTarget && setConfirmDeleteSkill(null)}>
          <section className="mp-wiz-dialog" role="alertdialog" aria-modal="true" style={{ width: "min(380px, calc(100vw - 32px))", padding: 24, gap: 14 }}>
            <h2 style={{ margin: 0, fontSize: 16 }}>Delete skill</h2>
            <p style={{ margin: 0, fontSize: 13.5, color: "var(--dim)" }}>
              Remove <strong>{confirmDeleteSkill}</strong> from your local skills library?
            </p>
            <div className="mp-wiz-foot-right">
              <button type="button" className="btn sm" onClick={() => setConfirmDeleteSkill(null)}>
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="btn primary sm"
                style={{ background: "var(--fail)", borderColor: "var(--fail)" }}
                onClick={() => void handleDeleteSkillConfirmed(confirmDeleteSkill)}
              >
                {t("Remove")}
              </button>
            </div>
          </section>
        </div>
      )}

      {creatingSkill && (
        <div className="mp-wiz-backdrop" onMouseDown={(e) => e.target === e.currentTarget && setCreatingSkill(false)}>
          <section className="mp-wiz-dialog" role="dialog" aria-modal="true" style={{ padding: 24, gap: 14 }}>
            <h2 style={{ margin: 0, fontSize: 17 }}>{t("Create custom skill")}</h2>
            <form
              style={{ display: "grid", gap: 12 }}
              onSubmit={(e) => {
                e.preventDefault();
                void handleCreateCustomSkill();
              }}
            >
              <div className="mp-wiz-card">
                <div className="mp-wiz-row">
                  <span className="mp-wiz-field-label">{t("Skill name")}</span>
                  <div className="mp-wiz-input-wrap">
                    <input autoFocus placeholder="e.g. pr-checklist" value={newSkillName} onChange={(e) => setNewSkillName(e.target.value)} />
                  </div>
                </div>
                <div className="mp-wiz-row">
                  <span className="mp-wiz-field-label">{t("Category")}</span>
                  <select value={newSkillCat} onChange={(e) => setNewSkillCat(e.target.value)}>
                    <option value="productivity">{t("Productivity")}</option>
                    <option value="coding">{t("Coding & Dev")}</option>
                    <option value="design">{t("Design")}</option>
                    <option value="data-analytics">{t("Data & Analytics")}</option>
                    <option value="documents">{t("Documents")}</option>
                    <option value="research">{t("Research")}</option>
                    <option value="automation">{t("Automation")}</option>
                    <option value="other">{t("Other")}</option>
                  </select>
                </div>
                <div className="mp-wiz-row">
                  <span className="mp-wiz-field-label">Description</span>
                  <div className="mp-wiz-input-wrap">
                    <input placeholder="Short summary of when Macron should use this skill" value={newSkillDesc} onChange={(e) => setNewSkillDesc(e.target.value)} />
                  </div>
                </div>
                <div className="mp-wiz-row">
                  <span className="mp-wiz-field-label">{t("Instructions")} (SKILL.md)</span>
                  <textarea rows={5} placeholder="# My Skill&#10;&#10;Step-by-step instructions…" value={newSkillBody} onChange={(e) => setNewSkillBody(e.target.value)} />
                </div>
              </div>
              <div className="mp-wiz-foot-right">
                <button type="button" className="btn sm" onClick={() => setCreatingSkill(false)}>
                  {t("Cancel")}
                </button>
                <button type="submit" className="btn primary sm" disabled={!newSkillName.trim() || !newSkillBody.trim() || busyKey === "skill-create"}>
                  {t("Save")}
                </button>
              </div>
            </form>
          </section>
        </div>
      )}
    </div>
  );
}
