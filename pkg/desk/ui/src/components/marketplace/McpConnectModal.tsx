import { useEffect, useMemo, useState } from "react";
import { errorText, loadServers } from "../../actions";
import { openExternalUrl, server } from "../../api";
import { useT } from "../../i18n";
import { Icon } from "../../icons";
import { useStore } from "../../store";
import type {
  MarketplaceApp,
  MarketplaceAuthFlow,
  MarketplaceConnectorState,
  MarketplaceStateResponse,
  Plugin,
  TelegramRemoteDeployment,
  TelegramRemoteDeployResponse,
} from "../../types";
import { StarBuddy } from "../StarBuddy";
import { AppMark } from "./AppMark";

export interface McpConnectModalProps {
  app?: MarketplaceApp;
  connector?: MarketplaceConnectorState;
  plugin?: Plugin;
  custom?: boolean;
  telegramMode?: "remote" | "local";
  prefillRemote?: TelegramRemoteDeployment;
  onClose: () => void;
  onUpdated: (res: MarketplaceStateResponse) => void;
}

function splitShellArgs(s: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quote = "";
  let has = false;
  for (const ch of s) {
    if (quote) {
      if (ch === quote) quote = "";
      else cur += ch;
    } else if (ch === '"' || ch === "'") {
      quote = ch;
      has = true;
    } else if (/\s/.test(ch)) {
      if (has || cur) out.push(cur);
      cur = "";
      has = false;
    } else {
      cur += ch;
    }
  }
  if (has || cur) out.push(cur);
  return out;
}

type ActiveMode = "telegram-remote" | "github" | "connector" | "link" | "key" | "local" | "custom";

export function McpConnectModal({
  app,
  connector,
  plugin,
  custom = false,
  telegramMode,
  prefillRemote,
  onClose,
  onUpdated,
}: McpConnectModalProps) {
  const t = useT();
  const marketTick = useStore((s) => s.marketplaceTick);
  const allServers = useStore((s) => s.servers);
  const sshServers = useMemo(() => (allServers || []).filter((s) => s.kind === "ssh"), [allServers]);

  const authFlows = useMemo<MarketplaceAuthFlow[]>(() => app?.server?.auth || [], [app]);
  const linkFlow = authFlows.find((f) => f.kind === "link");
  const keyFlow = authFlows.find((f) => f.kind === "key");
  const localFlow = authFlows.find((f) => f.kind === "local");
  const hasNativeConnector = Boolean(connector && connector.fields.length > 0);
  const isStdio = app?.server?.transport === "stdio";
  const isTelegram = app?.slug === "telegram";
  const isGitHub = app?.slug === "github";

  const initialMode = (): ActiveMode => {
    if (custom || !app) return "custom";
    if (app.slug === "telegram") return telegramMode === "local" ? "connector" : "telegram-remote";
    if (app.slug === "github") return "github";
    if (app.kind === "connector" && hasNativeConnector) return "connector";
    if (linkFlow) return "link";
    if (keyFlow) return "key";
    if (localFlow) return "local";
    if (hasNativeConnector) return "connector";
    return app.server?.transport === "http" ? "key" : "local";
  };

  const [mode, setMode] = useState<ActiveMode>(initialMode);
  const [busy, setBusy] = useState(false);
  const [phase, setPhase] = useState<"idle" | "connecting" | "waiting" | "failed">("idle");
  const [error, setError] = useState("");

  // Connector / Key fields
  const [values, setValues] = useState<Record<string, string>>({});
  const [showSecret, setShowSecret] = useState<Record<string, boolean>>({});

  // Custom MCP fields
  const [customName, setCustomName] = useState(plugin?.name || "");
  const [customTarget, setCustomTarget] = useState(plugin?.target || "");
  const [customPairs, setCustomPairs] = useState("");

  // OAuth PKCE waiting state
  const [oauthURL, setOAuthURL] = useState("");
  const [oauthState, setOAuthState] = useState("");
  const [copiedLink, setCopiedLink] = useState(false);
  const [redirectPaste, setRedirectPaste] = useState("");
  const [fallbackToken, setFallbackToken] = useState("");

  // GitHub browser sign-in & device flow state
  const [ghInfo, setGhInfo] = useState<{ deviceFlowAvailable: boolean; ghAvailable: boolean } | null>(null);
  const [ghDevice, setGhDevice] = useState<{ state: string; userCode: string; verificationUri: string } | null>(null);
  const [ghClientId, setGhClientId] = useState("");
  const [ghTokenDraft, setGhTokenDraft] = useState("");
  const [copiedGhCode, setCopiedGhCode] = useState(false);

  // Telegram remote SSH deploy fields
  const [tgServerId, setTgServerId] = useState(prefillRemote?.serverId || "");
  const [tgHost, setTgHost] = useState(prefillRemote?.host || "");
  const [tgUser, setTgUser] = useState(prefillRemote?.user || "root");
  const [tgPort, setTgPort] = useState(String(prefillRemote?.port || 22));
  const [tgAuthKind, setTgAuthKind] = useState<"password" | "key">("password");
  const [tgPassword, setTgPassword] = useState("");
  const [tgKeyPath, setTgKeyPath] = useState("");
  const [tgPassphrase, setTgPassphrase] = useState("");
  const [tgBotToken, setTgBotToken] = useState("");
  const [tgOwners, setTgOwners] = useState(
    prefillRemote?.owners || connector?.fields?.find((f) => f.key === "MACRON_OWNERS")?.default || "",
  );
  const [tgSyncLlm, setTgSyncLlm] = useState(true);
  const [tgSaveLocal, setTgSaveLocal] = useState(true);
  const [tgTrustNeed, setTgTrustNeed] = useState<{ fingerprint: string; message: string } | null>(null);
  const [tgDoneResult, setTgDoneResult] = useState<TelegramRemoteDeployResponse | null>(null);

  const [initialTick] = useState(marketTick);

  useEffect(() => {
    if (isTelegram) {
      void loadServers();
    }
    if (isGitHub) {
      server
        .marketplaceGitHubAuthInfo()
        .then((info) => setGhInfo(info))
        .catch(() => setGhInfo({ deviceFlowAvailable: false, ghAvailable: false }));
    }
  }, [isTelegram, isGitHub]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        if (!busy) onClose();
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [busy, onClose]);

  // Poll backend status & listen to WebSocket while waiting for OAuth callback or GitHub Device Flow.
  useEffect(() => {
    const activeState = mode === "github" ? ghDevice?.state || "" : oauthState;
    if (phase !== "waiting" || (!activeState && marketTick === initialTick) || !app) return;
    let alive = true;
    const poll = async () => {
      if (!alive) return;
      try {
        if (activeState) {
          const st = await server.marketplaceOAuthStatus(app.slug, activeState);
          if (!alive) return;
          if (st.status === "done") {
            const payload = st.statePayload || (await server.marketplaceState());
            if (!alive) return;
            onUpdated(payload);
            onClose();
            return;
          }
          if (st.status === "error" || st.status === "expired") {
            setPhase("failed");
            setError(st.error || "Sign-in did not complete. Please try again.");
            return;
          }
        } else if (marketTick !== initialTick) {
          const res = await server.marketplaceState();
          if (!alive) return;
          const found = (res.plugins || []).find(
            (p) => p.key === `@${app.slug}` || p.name.toLowerCase() === app.slug.toLowerCase(),
          );
          if (found && !found.error) {
            onUpdated(res);
            onClose();
          }
        }
      } catch {
        // Keep polling gracefully while user finishes authorization in browser
      }
    };
    void poll();
    const timer = window.setInterval(() => void poll(), mode === "github" ? 2000 : 1200);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [marketTick, phase, initialTick, app, mode, oauthState, ghDevice?.state, onUpdated, onClose]);

  const title = custom
    ? t("Add custom MCP")
    : isTelegram && mode === "telegram-remote"
      ? tgDoneResult
        ? `@${tgDoneResult.botUsername || "bot"} ${t("Live on Server")}`
        : `${t("Deploy to server")} · Telegram`
      : `${plugin || connector?.ready ? t("Configure") : t("Connect")} ${app?.name || ""}`;

  const bridgeState =
    phase === "failed"
      ? "broken"
      : phase === "connecting" || phase === "waiting"
        ? "connecting"
        : tgDoneResult?.ok || plugin?.status === "ready" || connector?.ready
          ? "connected"
          : "idle";

  const onSelectSavedServer = (id: string) => {
    setTgServerId(id);
    setTgTrustNeed(null);
    setError("");
    if (!id) return;
    const found = sshServers.find((s) => s.id === id);
    if (found) {
      setTgHost(found.host || "");
      setTgUser(found.user || "root");
      setTgPort(String(found.port || 22));
      if (found.key) {
        setTgAuthKind("key");
        setTgKeyPath(found.key);
      }
    }
  };

  const handleTelegramRemoteDeploy = async (trustFingerprint?: string) => {
    if (!tgHost.trim() && !tgServerId) {
      setPhase("failed");
      setError("Server IP or hostname is required.");
      return;
    }
    if (!tgBotToken.trim()) {
      setPhase("failed");
      setError("Enter your Telegram bot token from @BotFather.");
      return;
    }
    if (!tgOwners.trim()) {
      setPhase("failed");
      setError("Enter at least one Telegram owner numeric ID (send /id to @userinfobot).");
      return;
    }
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const portNum = Number.parseInt(tgPort, 10);
      const res = await server.marketplaceTelegramDeploy({
        serverId: tgServerId || undefined,
        host: tgHost.trim(),
        user: tgUser.trim() || "root",
        port: Number.isFinite(portNum) && portNum > 0 ? portNum : 22,
        key: tgAuthKind === "key" ? tgKeyPath.trim() : "",
        password: tgAuthKind === "password" ? tgPassword : "",
        passphrase: tgAuthKind === "key" ? tgPassphrase : "",
        trust: trustFingerprint || "",
        botToken: tgBotToken.trim(),
        owners: tgOwners.trim(),
        syncLlm: tgSyncLlm,
        saveLocal: tgSaveLocal,
      });
      if (res.serverId && !tgServerId) {
        setTgServerId(res.serverId);
      }
      if (res.need === "trust" && res.fingerprint) {
        setPhase("idle");
        setTgTrustNeed({ fingerprint: res.fingerprint, message: res.message || "Verify server SSH host key fingerprint" });
        return;
      }
      if (res.need && res.message) {
        setPhase("failed");
        setError(res.message);
        return;
      }
      if (!res.ok) {
        setPhase("failed");
        setError(res.message || "Deployment did not finish cleanly.");
        return;
      }
      setTgTrustNeed(null);
      setTgDoneResult(res);
      setPhase("idle");
      onUpdated(res);
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSaveConnector = async () => {
    if (!app || !connector) return;
    const patch: Record<string, string> = {};
    for (const f of connector.fields) {
      if (Object.prototype.hasOwnProperty.call(values, f.key)) {
        patch[f.key] = values[f.key];
      }
    }
    if (!Object.keys(patch).length) {
      onClose();
      return;
    }
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const res = await server.marketplaceConnectApp(app.slug, {
        mode: "connector",
        values: patch,
        test: true,
      });
      onUpdated(res);
      if (res.testOk === false && res.testError) {
        setPhase("failed");
        setError(res.testError);
        return;
      }
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleConnectKeyOrLocal = async () => {
    if (!app?.server) return;
    setError("");
    let target = app.server.transport === "http" ? app.server.url || "" : app.server.command || "";
    const args = app.server.args ? [...app.server.args] : [];
    const env: Record<string, string> = {};

    if (mode === "key" && keyFlow?.fields?.length) {
      for (const field of keyFlow.fields) {
        const val = (values[field.id] ?? "").trim();
        if (!field.optional && !val) {
          setPhase("failed");
          setError(`${field.label} is required.`);
          return;
        }
        if (field.url && val && !isStdio) {
          target = val;
          continue;
        }
        const keyName = isStdio ? field.env : field.header;
        if (keyName && val) {
          env[keyName] = `${field.prefix ?? ""}${val}`;
        }
      }
    } else if (mode === "key" && !keyFlow?.fields?.length && fallbackToken.trim()) {
      const raw = fallbackToken.trim();
      env["Authorization"] = raw.toLowerCase().startsWith("bearer ") ? raw : `Bearer ${raw}`;
    }

    setBusy(true);
    setPhase("connecting");
    try {
      const res = await server.marketplaceConnectApp(app.slug, {
        mode: "mcp",
        name: app.slug,
        target,
        args,
        env,
        replaceKey: plugin?.key,
        test: true,
      });
      onUpdated(res);
      if (res.plugin && (res.plugin.error || (res.plugin.enabled && res.plugin.status !== "ready"))) {
        setPhase("failed");
        setError(res.plugin.error || `Server is ${res.plugin.status}`);
        return;
      }
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleStartOAuth = async () => {
    if (!app?.server) return;
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const r = await server.marketplaceOAuthStart(app.slug, app.server.url);
      if (!r.oauthSupported || !r.authUrl) {
        setPhase("failed");
        setError(r.error || "Browser sign-in is unavailable for this server. Enter a Bearer token or API key instead.");
        setBusy(false);
        return;
      }
      setOAuthURL(r.authUrl);
      setOAuthState(r.state || "");
      setPhase("waiting");
      void openExternalUrl(r.authUrl, true);
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleGitHubDeviceStart = async (explicitClientId?: string) => {
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const dc = await server.marketplaceGitHubDeviceStart(explicitClientId || ghClientId.trim() || undefined);
      setGhDevice({ state: dc.state, userCode: dc.userCode, verificationUri: dc.verificationUri });
      setGhInfo((prev) => ({ deviceFlowAvailable: true, ghAvailable: Boolean(prev?.ghAvailable) }));
      setPhase("waiting");
      void openExternalUrl(dc.verificationUri, true);
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleGitHubCLIImport = async () => {
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const res = await server.marketplaceGitHubImportCLI();
      onUpdated(res);
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleGitHubSaveToken = async () => {
    const tok = ghTokenDraft.trim();
    if (!tok) {
      setPhase("failed");
      setError("Paste the GitHub token created in your browser.");
      return;
    }
    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const res = await server.marketplaceConnectApp("github", {
        mode: "connector",
        values: { GITHUB_TOKEN: tok },
        test: true,
      });
      onUpdated(res);
      if (res.testOk === false && res.testError) {
        setPhase("failed");
        setError(res.testError);
        return;
      }
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCompleteOAuthPaste = async () => {
    if (!redirectPaste.trim()) return;
    setBusy(true);
    setError("");
    try {
      const res = await server.marketplaceOAuthComplete(redirectPaste.trim());
      onUpdated(res);
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCustomSubmit = async () => {
    const cleanName = customName.trim();
    const rawTarget = customTarget.trim();
    if (!cleanName || !rawTarget) return;

    const isURL = /^https?:\/\//i.test(rawTarget);
    let target = rawTarget;
    let args: string[] = [];
    if (!isURL) {
      const parts = splitShellArgs(rawTarget);
      target = parts[0] || "";
      args = parts.slice(1);
    }
    const env: Record<string, string> = {};
    for (const rawLine of customPairs.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line) continue;
      const sep = isURL ? (line.includes(":") ? ":" : "=") : line.includes("=") ? "=" : ":";
      const idx = line.indexOf(sep);
      if (idx <= 0) continue;
      env[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
    }

    setBusy(true);
    setPhase("connecting");
    setError("");
    try {
      const res = await server.marketplaceConnectApp(cleanName, {
        mode: "mcp",
        name: cleanName,
        target,
        args,
        env,
        replaceKey: plugin?.key,
        test: true,
      });
      onUpdated(res);
      if (res.plugin && (res.plugin.error || (res.plugin.enabled && res.plugin.status !== "ready"))) {
        setPhase("failed");
        setError(res.plugin.error || `Server is ${res.plugin.status}`);
        return;
      }
      onClose();
    } catch (e) {
      setPhase("failed");
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const docsURL = mode === "key" ? keyFlow?.docsUrl : mode === "local" ? localFlow?.docsUrl : app?.docsUrl;
  const docsLabel = mode === "key" ? keyFlow?.docsLabel || t("Documentation") : mode === "local" ? localFlow?.docsLabel || t("Documentation") : t("Documentation");

  return (
    <div
      className="mp-wiz-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <section className="mp-wiz-dialog" role="dialog" aria-modal="true" aria-label={title}>
        <button type="button" className="icon-btn sm mp-wiz-close" aria-label={t("Close")} disabled={busy} onClick={onClose}>
          <Icon name="x" size={14} />
        </button>

        <div className="mp-wiz-head">
          <div className="mp-wiz-logos" aria-hidden="true">
            <span className="mp-wiz-macron">
              <StarBuddy variant="stage" size="xs" mood={phase === "connecting" || phase === "waiting" ? "working" : phase === "failed" ? "error" : "idle"} />
            </span>
            <span className={`mp-wiz-bridge ${bridgeState}`} />
            <AppMark slug={app?.slug || "custom-mcp"} name={app?.name || customName || "MCP"} hasIcon={app?.hasIcon} size="sm" custom={custom} />
          </div>
          <h2>{title}</h2>
          <p>
            {mode === "custom"
              ? "Add a remote HTTP MCP URL or a local STDIO command. Its tools become available directly inside Macron."
              : mode === "telegram-remote"
                ? tgDoneResult
                  ? "Macron installed your Telegram bot securely on the server and started the service."
                  : "Install Macron on your Linux server over SSH, configure your bot token, and run it persistently."
                : mode === "github"
                  ? "Connect your GitHub account cleanly in your browser so Macron can inspect repos, issues, and pull requests."
                  : mode === "connector"
                    ? `Enter the credentials required to connect ${app?.name || "this integration"} on this computer.`
                    : mode === "local"
                      ? `Follow these steps on your computer to connect ${app?.name || "this app"}.`
                      : mode === "link"
                        ? `Sign in to connect your ${app?.name || ""} account to Macron.`
                        : `Configure credentials for ${app?.name || "this integration"}.`}
          </p>
        </div>

        <form
          className="mp-wiz-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (mode === "custom") void handleCustomSubmit();
            else if (mode === "telegram-remote") {
              if (tgDoneResult) onClose();
              else void handleTelegramRemoteDeploy(tgTrustNeed?.fingerprint);
            } else if (mode === "github") {
              if (ghInfo?.deviceFlowAvailable && phase !== "waiting") void handleGitHubDeviceStart();
              else if (ghTokenDraft.trim()) void handleGitHubSaveToken();
              else void openExternalUrl("https://github.com/settings/tokens/new?description=Macron+Agent&scopes=repo,read:user,workflow", true);
            } else if (mode === "connector") void handleSaveConnector();
            else if (mode === "link") void handleStartOAuth();
            else void handleConnectKeyOrLocal();
          }}
        >
          <div className="mp-wiz-scroll">
            {isTelegram && mode === "telegram-remote" && (
              <div className="mp-stepper" aria-label="Deployment progress">
                <span className={`mp-step-item ${tgDoneResult ? "done" : "active"}`}>
                  <span className="mp-step-num">{tgDoneResult ? "✓" : "1"}</span>
                  <span>{t("Bot & Server")}</span>
                </span>
                <span className="mp-step-line" aria-hidden="true" />
                <span className={`mp-step-item ${tgDoneResult ? "done" : ""}`}>
                  <span className="mp-step-num">{tgDoneResult ? "✓" : "2"}</span>
                  <span>{t("Live on Server")}</span>
                </span>
              </div>
            )}

            {mode === "github" && (
              <div className="mp-wiz-card">
                {ghInfo?.ghAvailable && (
                  <div className="mp-wiz-row">
                    <div className="mp-wiz-field-top">
                      <div>
                        <div className="name" style={{ fontSize: 13 }}>GitHub CLI detected on this computer</div>
                        <div className="meta">Import your existing <code dir="ltr">gh</code> session in one click without copying any token.</div>
                      </div>
                      <button type="button" className="btn primary sm" disabled={busy} onClick={() => void handleGitHubCLIImport()}>
                        {t("Connect")}
                      </button>
                    </div>
                  </div>
                )}

                {phase === "waiting" && ghDevice ? (
                  <div className="mp-wiz-row">
                    <span className="mp-wiz-field-label">{t("Enter this one-time code on GitHub")}</span>
                    <div className="mp-otp-box">
                      <code className="mp-otp-code" dir="ltr">{ghDevice.userCode}</code>
                      <button
                        type="button"
                        className="btn sm"
                        onClick={() => {
                          void navigator.clipboard?.writeText(ghDevice.userCode);
                          setCopiedGhCode(true);
                          window.setTimeout(() => setCopiedGhCode(false), 1800);
                        }}
                      >
                        <Icon name={copiedGhCode ? "check" : "copy"} size={13} />
                        <span>{copiedGhCode ? t("Copied") : t("Copy")}</span>
                      </button>
                    </div>
                    <div style={{ display: "flex", alignItems: "center", gap: 8, marginTop: 4, flexWrap: "wrap" }}>
                      <span className="spin" />
                      <span className="meta">{t("Waiting for browser authorization…")}</span>
                      <a
                        className="mp-ext-link"
                        style={{ marginInlineStart: "auto", fontSize: 12 }}
                        href={ghDevice.verificationUri}
                        target="_blank"
                        rel="noreferrer"
                      >
                        <span>{t("Open GitHub")}</span>
                        <Icon name="external" size={12} />
                      </a>
                    </div>
                  </div>
                ) : ghInfo?.deviceFlowAvailable ? (
                  <div className="mp-wiz-row">
                    <span className="meta">
                      Opens GitHub in your browser to authorize Macron safely via OAuth Device Flow. No token copy-pasting needed.
                    </span>
                  </div>
                ) : (
                  <>
                    <div className="mp-wiz-row">
                      <div className="mp-wiz-field-top">
                        <span className="mp-wiz-field-label">1. Authorize in browser</span>
                        <button
                          type="button"
                          className="btn sm"
                          disabled={busy}
                          onClick={() =>
                            void openExternalUrl(
                              "https://github.com/settings/tokens/new?description=Macron+Agent&scopes=repo,read:user,workflow",
                              true,
                            )
                          }
                        >
                          <Icon name="external" size={12} />
                          <span>{t("Open GitHub")}</span>
                        </button>
                      </div>
                      <span className="meta">
                        Scopes (<code dir="ltr">repo</code>, <code dir="ltr">read:user</code>, <code dir="ltr">workflow</code>) are pre-filled automatically. Click Generate token in GitHub, then paste it below.
                      </span>
                    </div>
                    <div className="mp-wiz-row">
                      <div className="mp-wiz-field-top">
                        <span className="mp-wiz-field-label">2. Paste generated token</span>
                        <button
                          type="button"
                          className="icon-btn sm"
                          aria-label={showSecret["gh"] ? "Hide" : "Show"}
                          onClick={() => setShowSecret((prev) => ({ ...prev, gh: !prev["gh"] }))}
                        >
                          <Icon name={showSecret["gh"] ? "eyeOff" : "eye"} size={13} />
                        </button>
                      </div>
                      <div className="mp-wiz-input-wrap">
                        <input
                          type={showSecret["gh"] ? "text" : "password"}
                          dir="ltr"
                          autoComplete="off"
                          spellCheck={false}
                          placeholder={connector?.fields?.[0]?.set ? "•••••••• (already connected — paste new to replace)" : "ghp_… or github_pat_…"}
                          value={ghTokenDraft}
                          disabled={busy}
                          onChange={(e) => {
                            setError("");
                            setPhase("idle");
                            setGhTokenDraft(e.target.value);
                          }}
                        />
                      </div>
                    </div>
                    <div className="mp-wiz-row">
                      <details className="mp-wiz-details">
                        <summary>Use OAuth Device Flow Client ID instead (optional)</summary>
                        <div className="mp-wiz-input-wrap" style={{ marginTop: 8 }}>
                          <input
                            dir="ltr"
                            spellCheck={false}
                            placeholder="GitHub OAuth / App Client ID (e.g. Iv23li…)"
                            value={ghClientId}
                            disabled={busy}
                            onChange={(e) => setGhClientId(e.target.value)}
                          />
                          <button
                            type="button"
                            className="btn sm"
                            disabled={!ghClientId.trim() || busy}
                            onClick={() => void handleGitHubDeviceStart(ghClientId.trim())}
                          >
                            Start Device Flow
                          </button>
                        </div>
                      </details>
                    </div>
                  </>
                )}

                <div className="mp-wiz-privacy">
                  <Icon name="shield" size={14} />
                  <span>{t("Credentials stay encrypted locally on this computer.")}</span>
                </div>
              </div>
            )}

          {mode === "telegram-remote" && tgDoneResult && (
            <div className="mp-wiz-card" style={{ padding: "14px 16px", gap: 12 }}>
              <ul className="mp-deploy-steps">
                {(tgDoneResult.steps || []).map((st, idx) => (
                  <li key={idx}>
                    <Icon name="check" size={14} className="ok-text" />
                    <span>{st}</span>
                  </li>
                ))}
              </ul>
              {tgDoneResult.deployment && (
                <div className="meta" dir="ltr" style={{ borderTop: "1px solid var(--line)", paddingTop: 10 }}>
                  {tgDoneResult.deployment.user}@{tgDoneResult.deployment.host}:{tgDoneResult.deployment.port || 22} ·{" "}
                  @{tgDoneResult.deployment.botUsername} · {tgDoneResult.deployment.service || "service"} ·{" "}
                  {tgDoneResult.deployment.version || "ready"}
                </div>
              )}
            </div>
          )}

          {mode === "telegram-remote" && !tgDoneResult && (
            <div className="mp-wiz-card">
              {sshServers.length > 0 && (
                <div className="mp-wiz-row">
                  <span className="mp-wiz-field-label">Saved server</span>
                  <select value={tgServerId} disabled={busy} onChange={(e) => onSelectSavedServer(e.target.value)}>
                    <option value="">New SSH server…</option>
                    {sshServers.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name} ({s.user ? `${s.user}@` : ""}
                        {s.host}
                        {s.port && s.port !== 22 ? `:${s.port}` : ""})
                      </option>
                    ))}
                  </select>
                </div>
              )}

              <div className="mp-wiz-row">
                <span className="mp-wiz-field-label">
                  Server IP or hostname <span style={{ color: "var(--fail)" }}>*</span>
                </span>
                <div className="mp-wiz-input-wrap" style={{ display: "grid", gridTemplateColumns: "minmax(0, 1fr) 92px 72px", gap: 6 }}>
                  <input
                    dir="ltr"
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="root@203.0.113.10"
                    value={tgHost}
                    disabled={busy}
                    onChange={(e) => {
                      setTgHost(e.target.value);
                      setTgTrustNeed(null);
                      setError("");
                    }}
                  />
                  <input
                    dir="ltr"
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="root"
                    title="SSH username"
                    value={tgUser}
                    disabled={busy}
                    onChange={(e) => setTgUser(e.target.value)}
                  />
                  <input
                    dir="ltr"
                    type="number"
                    min={1}
                    max={65535}
                    placeholder="22"
                    title="SSH port"
                    value={tgPort}
                    disabled={busy}
                    onChange={(e) => setTgPort(e.target.value)}
                  />
                </div>
              </div>

              <div className="mp-wiz-row">
                <div className="mp-wiz-field-top">
                  <span className="mp-wiz-field-label">SSH authentication</span>
                  <div className="mp-seg" style={{ height: 28 }}>
                    <button
                      type="button"
                      className={tgAuthKind === "password" ? "on" : ""}
                      onClick={() => setTgAuthKind("password")}
                    >
                      Password
                    </button>
                    <button
                      type="button"
                      className={tgAuthKind === "key" ? "on" : ""}
                      onClick={() => setTgAuthKind("key")}
                    >
                      SSH Key
                    </button>
                  </div>
                </div>
                {tgAuthKind === "password" ? (
                  <div className="mp-wiz-input-wrap">
                    <input
                      type={showSecret["ssh-pw"] ? "text" : "password"}
                      dir="ltr"
                      autoComplete="off"
                      placeholder="SSH password (leave blank if using default SSH key/agent)"
                      value={tgPassword}
                      disabled={busy}
                      onChange={(e) => setTgPassword(e.target.value)}
                    />
                    <button
                      type="button"
                      className="icon-btn sm"
                      aria-label={showSecret["ssh-pw"] ? "Hide" : "Show"}
                      onClick={() => setShowSecret((prev) => ({ ...prev, "ssh-pw": !prev["ssh-pw"] }))}
                    >
                      <Icon name={showSecret["ssh-pw"] ? "eyeOff" : "eye"} size={13} />
                    </button>
                  </div>
                ) : (
                  <div style={{ display: "grid", gap: 6 }}>
                    <div className="mp-wiz-input-wrap">
                      <input
                        dir="ltr"
                        autoComplete="off"
                        spellCheck={false}
                        placeholder="~/.ssh/id_ed25519"
                        value={tgKeyPath}
                        disabled={busy}
                        onChange={(e) => setTgKeyPath(e.target.value)}
                      />
                    </div>
                    <div className="mp-wiz-input-wrap">
                      <input
                        type="password"
                        dir="ltr"
                        autoComplete="off"
                        placeholder="Key passphrase (optional)"
                        value={tgPassphrase}
                        disabled={busy}
                        onChange={(e) => setTgPassphrase(e.target.value)}
                      />
                    </div>
                  </div>
                )}
              </div>

              <div className="mp-wiz-row">
                <div className="mp-wiz-field-top">
                  <span className="mp-wiz-field-label" dir="ltr">
                    TELEGRAM_BOT_TOKEN <span style={{ color: "var(--fail)" }}>*</span>
                  </span>
                  <button
                    type="button"
                    className="icon-btn sm"
                    aria-label={showSecret["tg-tok"] ? "Hide" : "Show"}
                    onClick={() => setShowSecret((prev) => ({ ...prev, "tg-tok": !prev["tg-tok"] }))}
                  >
                    <Icon name={showSecret["tg-tok"] ? "eyeOff" : "eye"} size={13} />
                  </button>
                </div>
                <div className="mp-wiz-input-wrap">
                  <input
                    type={showSecret["tg-tok"] ? "text" : "password"}
                    dir="ltr"
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="123456789:AAH... from @BotFather"
                    value={tgBotToken}
                    disabled={busy}
                    onChange={(e) => {
                      setTgBotToken(e.target.value);
                      setError("");
                    }}
                  />
                </div>
              </div>

              <div className="mp-wiz-row">
                <span className="mp-wiz-field-label" dir="ltr">
                  MACRON_OWNERS <span style={{ color: "var(--fail)" }}>*</span>
                </span>
                <div className="mp-wiz-input-wrap">
                  <input
                    dir="ltr"
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="Comma-separated Telegram user IDs (send /id to @userinfobot)"
                    value={tgOwners}
                    disabled={busy}
                    onChange={(e) => {
                      setTgOwners(e.target.value);
                      setError("");
                    }}
                  />
                </div>
              </div>

              <div className="mp-wiz-row" style={{ gap: 6 }}>
                <label className="mp-check-row">
                  <input type="checkbox" checked={tgSyncLlm} disabled={busy} onChange={(e) => setTgSyncLlm(e.target.checked)} />
                  <span>Sync active LLM provider configuration to the remote server</span>
                </label>
                <label className="mp-check-row">
                  <input type="checkbox" checked={tgSaveLocal} disabled={busy} onChange={(e) => setTgSaveLocal(e.target.checked)} />
                  <span>Also keep bot credentials configured in local Marketplace</span>
                </label>
              </div>
            </div>
          )}

          {mode === "telegram-remote" && tgTrustNeed && !tgDoneResult && (
            <div className="mp-fp-box" role="alert">
              <strong>First connection to this server: verify SSH host key</strong>
              <span style={{ color: "var(--dim)" }}>{tgTrustNeed.message}</span>
              <code className="mp-fp-code" dir="ltr">
                {tgTrustNeed.fingerprint}
              </code>
            </div>
          )}

          {mode === "connector" && connector && (
            <div className="mp-wiz-card">
              {connector.fields.map((f) => (
                <div key={f.key} className="mp-wiz-row">
                  <div className="mp-wiz-field-top">
                    <span className="mp-wiz-field-label" dir="ltr">
                      {f.key}
                      {f.set && <Icon name="check" size={13} className="ok-text" />}
                    </span>
                    {f.secret && (
                      <button
                        type="button"
                        className="icon-btn sm"
                        aria-label={showSecret[f.key] ? "Hide" : "Show"}
                        onClick={() => setShowSecret((prev) => ({ ...prev, [f.key]: !prev[f.key] }))}
                      >
                        <Icon name={showSecret[f.key] ? "eyeOff" : "eye"} size={13} />
                      </button>
                    )}
                  </div>
                  <div className="mp-wiz-input-wrap">
                    <input
                      type={f.secret && !showSecret[f.key] ? "password" : "text"}
                      dir="ltr"
                      autoComplete="off"
                      spellCheck={false}
                      placeholder={f.set ? "•••••••• (leave blank to keep)" : f.default || f.purpose}
                      value={values[f.key] ?? ""}
                      disabled={busy}
                      onChange={(e) => {
                        setError("");
                        setPhase("idle");
                        setValues((prev) => ({ ...prev, [f.key]: e.target.value }));
                      }}
                    />
                  </div>
                  {f.purpose && <span className="meta">{f.purpose}</span>}
                </div>
              ))}
              <div className="mp-wiz-privacy">
                <Icon name="shield" size={14} />
                <span>{t("Credentials stay encrypted locally on this computer.")}</span>
              </div>
            </div>
          )}

          {mode === "key" && (
            <div className="mp-wiz-card">
              {keyFlow?.fields && keyFlow.fields.length > 0 ? (
                keyFlow.fields.map((f) => {
                  const secretField = !f.url;
                  return (
                    <div key={f.id} className="mp-wiz-row">
                      <div className="mp-wiz-field-top">
                        <span className="mp-wiz-field-label">
                          {f.label}
                          {!f.optional && <span style={{ color: "var(--fail)" }}>*</span>}
                        </span>
                        {secretField && (
                          <button
                            type="button"
                            className="icon-btn sm"
                            aria-label={showSecret[f.id] ? "Hide" : "Show"}
                            onClick={() => setShowSecret((prev) => ({ ...prev, [f.id]: !prev[f.id] }))}
                          >
                            <Icon name={showSecret[f.id] ? "eyeOff" : "eye"} size={13} />
                          </button>
                        )}
                      </div>
                      <div className="mp-wiz-input-wrap">
                        <input
                          type={secretField && !showSecret[f.id] ? "password" : f.url ? "url" : "text"}
                          dir="ltr"
                          autoComplete="off"
                          spellCheck={false}
                          placeholder={f.placeholder || (f.url ? app?.server?.url : "")}
                          value={values[f.id] ?? ""}
                          disabled={busy}
                          onChange={(e) => {
                            setError("");
                            setPhase("idle");
                            setValues((prev) => ({ ...prev, [f.id]: e.target.value }));
                          }}
                        />
                      </div>
                      {f.hint && <span className="meta">{f.hint}</span>}
                    </div>
                  );
                })
              ) : (
                <div className="mp-wiz-row">
                  <div className="mp-wiz-field-top">
                    <span className="mp-wiz-field-label">API key or Bearer token</span>
                    <button
                      type="button"
                      className="icon-btn sm"
                      aria-label={showSecret["tok"] ? "Hide" : "Show"}
                      onClick={() => setShowSecret((prev) => ({ ...prev, tok: !prev["tok"] }))}
                    >
                      <Icon name={showSecret["tok"] ? "eyeOff" : "eye"} size={13} />
                    </button>
                  </div>
                  <div className="mp-wiz-input-wrap">
                    <input
                      type={showSecret["tok"] ? "text" : "password"}
                      dir="ltr"
                      autoComplete="off"
                      spellCheck={false}
                      placeholder="Authorization Bearer token…"
                      value={fallbackToken}
                      disabled={busy}
                      onChange={(e) => {
                        setError("");
                        setPhase("idle");
                        setFallbackToken(e.target.value);
                      }}
                    />
                  </div>
                  <span className="meta">
                    Sent as an <code dir="ltr">Authorization: Bearer</code> header to{" "}
                    <code dir="ltr">{app?.server?.url}</code>.
                  </span>
                </div>
              )}
              <div className="mp-wiz-privacy">
                <Icon name="shield" size={14} />
                <span>{t("Credentials stay encrypted locally on this computer.")}</span>
              </div>
            </div>
          )}

          {mode === "local" && (
            <div className="mp-wiz-card">
              {localFlow?.steps && localFlow.steps.length > 0 && (
                <div className="mp-wiz-row">
                  <div className="mp-wiz-field-label">Setup checklist</div>
                  <ol className="mp-wiz-steps">
                    {localFlow.steps.map((s, idx) => (
                      <li key={idx}>{s}</li>
                    ))}
                  </ol>
                </div>
              )}
              <div className="mp-wiz-row">
                <span className="meta">{isStdio ? "Command" : "Server address"}</span>
                <code className="mono" dir="ltr" style={{ fontSize: 12, overflowWrap: "anywhere" }}>
                  {isStdio
                    ? `${app?.server?.command || ""} ${(app?.server?.args || []).join(" ")}`.trim()
                    : app?.server?.url}
                </code>
              </div>
              {localFlow?.note && <div className="mp-wiz-privacy">{localFlow.note}</div>}
            </div>
          )}

          {mode === "link" && (
            <div className="mp-wiz-card">
              <div className="mp-wiz-row">
                <span className="meta">Endpoint</span>
                <code className="mono" dir="ltr" style={{ fontSize: 12, overflowWrap: "anywhere" }}>
                  {app?.server?.url}
                </code>
              </div>
              {phase === "waiting" && oauthURL && (
                <div className="mp-wiz-row">
                  <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, flexWrap: "wrap" }}>
                    <span className="mp-wiz-field-label">
                      <span className="spin" />
                      <span>{t("Waiting for sign-in…")}</span>
                    </span>
                    <div style={{ display: "flex", gap: 6 }}>
                      <button
                        type="button"
                        className="btn sm"
                        onClick={() => void openExternalUrl(oauthURL, true)}
                      >
                        <Icon name="external" size={12} />
                        <span>{t("Open browser")}</span>
                      </button>
                      <button
                        type="button"
                        className="btn sm"
                        onClick={() => {
                          void navigator.clipboard?.writeText(oauthURL);
                          setCopiedLink(true);
                          window.setTimeout(() => setCopiedLink(false), 1800);
                        }}
                      >
                        <Icon name="copy" size={12} />
                        <span>{copiedLink ? t("Copied") : t("Copy link")}</span>
                      </button>
                    </div>
                  </div>
                  <details className="mp-wiz-details" style={{ marginTop: 4 }}>
                    <summary>Having trouble returning automatically? Paste callback link</summary>
                    <div className="mp-wiz-input-wrap" style={{ marginTop: 8 }}>
                      <input
                        type="url"
                        dir="ltr"
                        placeholder={t("Paste redirect link") + " (http://127.0.0.1…/callback?code=…)"}
                        value={redirectPaste}
                        onChange={(e) => setRedirectPaste(e.target.value)}
                      />
                      <button type="button" className="btn sm" disabled={!redirectPaste.trim() || busy} onClick={() => void handleCompleteOAuthPaste()}>
                        {t("Complete")}
                      </button>
                    </div>
                  </details>
                </div>
              )}
              <div className="mp-wiz-privacy">
                <Icon name="shield" size={14} />
                <span>Authorization finishes automatically once you approve in your browser.</span>
              </div>
            </div>
          )}

          {mode === "custom" && (
            <div className="mp-wiz-card">
              <div className="mp-wiz-row">
                <span className="mp-wiz-field-label">{t("Name")}</span>
                <div className="mp-wiz-input-wrap">
                  <input
                    autoFocus
                    spellCheck={false}
                    placeholder="e.g. github-enterprise"
                    value={customName}
                    onChange={(e) => setCustomName(e.target.value)}
                  />
                </div>
              </div>
              <div className="mp-wiz-row">
                <span className="mp-wiz-field-label">{t("Command or address")}</span>
                <div className="mp-wiz-input-wrap">
                  <input
                    spellCheck={false}
                    dir="ltr"
                    placeholder="https://example.com/mcp  or  npx -y @modelcontextprotocol/server-memory"
                    value={customTarget}
                    onChange={(e) => setCustomTarget(e.target.value)}
                  />
                </div>
              </div>
              <div className="mp-wiz-row">
                <span className="mp-wiz-field-label">
                  {/^https?:\/\//i.test(customTarget.trim()) ? "Headers (one per line)" : "Environment variables (one per line)"}
                </span>
                <textarea
                  rows={3}
                  dir="ltr"
                  spellCheck={false}
                  placeholder={/^https?:\/\//i.test(customTarget.trim()) ? "Authorization: Bearer …" : "API_KEY=…"}
                  value={customPairs}
                  onChange={(e) => setCustomPairs(e.target.value)}
                />
              </div>
            </div>
          )}

          {docsURL && !tgDoneResult && (
            <div style={{ display: "flex", justifyContent: "flex-start" }}>
              <a className="mp-ext-link" href={docsURL} target="_blank" rel="noreferrer" style={{ fontSize: 12.5 }}>
                <span>{docsLabel}</span>
                <Icon name="external" size={12} />
              </a>
            </div>
          )}

          {error && (
            <div className="mp-banner bad" role="alert" dir="auto">
              <Icon name="alert" size={14} />
              <span>{error}</span>
            </div>
          )}
          </div>

          <div className="mp-wiz-foot">
            <div style={{ display: "flex", gap: 6, flexWrap: "wrap" }}>
              {isTelegram && !tgDoneResult && (
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setPhase("idle");
                    setMode(mode === "telegram-remote" ? "connector" : "telegram-remote");
                  }}
                >
                  {mode === "telegram-remote" ? t("Run locally instead") : t("Deploy to server")}
                </button>
              )}
              {mode === "link" && (
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setPhase("idle");
                    setMode("key");
                  }}
                >
                  {t("Use API key / token instead")}
                </button>
              )}
              {mode === "key" && linkFlow && (
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setPhase("idle");
                    setMode("link");
                  }}
                >
                  {t("Use browser sign-in")}
                </button>
              )}
              {!isTelegram && !isGitHub && hasNativeConnector && mode !== "connector" && !custom && (
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setPhase("idle");
                    setMode("connector");
                  }}
                >
                  Built-in credentials
                </button>
              )}
              {app?.server && hasNativeConnector && mode === "connector" && !isTelegram && (
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setPhase("idle");
                    setMode(linkFlow ? "link" : keyFlow ? "key" : "local");
                  }}
                >
                  Use MCP server
                </button>
              )}
            </div>

            <div className="mp-wiz-foot-right">
              {!tgDoneResult && (
                <button type="button" className="btn sm" disabled={busy} onClick={onClose}>
                  {t("Cancel")}
                </button>
              )}
              {!(mode === "github" && phase === "waiting" && ghDevice) && (
                <button
                  type="submit"
                  className="btn primary sm"
                  disabled={
                    busy ||
                    (mode === "link" && phase === "waiting") ||
                    (mode === "custom" && (!customName.trim() || !customTarget.trim()))
                  }
                >
                  {busy
                    ? mode === "telegram-remote"
                      ? t("Installing on server…")
                      : t("Connecting…")
                    : mode === "link" && phase === "waiting"
                      ? t("Waiting for browser…")
                      : tgDoneResult
                        ? t("Done")
                        : mode === "telegram-remote"
                          ? tgTrustNeed
                            ? t("Trust fingerprint & deploy")
                            : t("Install & launch bot")
                          : mode === "github"
                            ? ghTokenDraft.trim()
                              ? t("Connect & verify")
                              : ghInfo?.deviceFlowAvailable
                                ? t("Continue on GitHub")
                                : t("Continue on GitHub")
                            : mode === "link"
                              ? phase === "failed"
                                ? t("Try again")
                                : t("Continue in browser")
                              : mode === "connector"
                                ? t("Connect & verify")
                                : mode === "custom"
                                  ? t("Add and connect")
                                  : t("Connect")}
                </button>
              )}
            </div>
          </div>
        </form>
      </section>
    </div>
  );
}
