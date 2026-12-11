import { useSyncExternalStore } from "react";
import { local } from "./format";
import type { Lang } from "./i18n";
import type { Ask, Block, BrowserState, ChangesResponse, Info, Live, Mode, ProviderDetail, ServerView, Summary, ThreadSummary, Tuning, UpdateStatus } from "./types";

export type Theme = "system" | "dark" | "light";
export type Density = "compact" | "comfortable" | "spacious";
export type MotionPref = "full" | "reduced";
export type RightTab = "plan" | "changes" | "activity" | "browser";

export type SettingsSectionId =
  | "general"
  | "appearance"
  | "language"
  | "providers"
  | "routing"
  | "moa"
  | "parameters"
  | "soul"
  | "memory"
  | "skills"
  | "browser"
  | "execution"
  | "approvals"
  | "diagnostics"
  | "updates"
  | "about";

export type Dialog =
  | { kind: "ask"; ask: Ask }
  | { kind: "palette"; mode: "root" | "models" }
  | { kind: "folder" }
  | { kind: "settings"; section?: SettingsSectionId }
  | { kind: "marketplace"; tab?: "apps" | "skills"; slug?: string; connect?: boolean }
  | { kind: "status" }
  | { kind: "search" }
  | { kind: "model-connect" }
  | { kind: "provider-edit"; provider?: ProviderDetail }
  | { kind: "server-auth"; id: string; need: "trust" | "password" | "passphrase"; fingerprint?: string; message?: string; install?: boolean }
  | { kind: "server-install"; id: string; update: boolean; secrets?: { password?: string; passphrase?: string; trust?: string } }
  | null;

export interface State {
  online: boolean | null;
  machine: string;
  tuning: Tuning | null;
  servers: ServerView[];
  wsl: boolean;
  info: Info;
  mode: Mode;
  projects: Summary[];
  defaultId: string;
  home: string;
  current: string;
  blocks: Block[];
  fresh: number;
  live: Live;
  lastTook: number;
  dialog: Dialog;
  settingsBg: SettingsSectionId | null;
  errorAlert: string | null;
  theme: Theme;
  density: Density;
  motion: MotionPref;
  lang: Lang;
  sideOpen: boolean;
  sideCollapsed: boolean;
  sideWidth: number;
  planOpen: boolean;
  changesOpen: boolean;
  companionOpen: boolean;
  rightTab: RightTab;
  changes: ChangesResponse | null;
  browserView: BrowserState | null;
  browserExpanded: boolean;
  browserCursor: string;
  activeThread: string;
  threads: ThreadSummary[];
  update: UpdateStatus | null;
  unseen: boolean;
  composerTyping: boolean;
  composerCaretRatio: number;
  lastTurnResult: { ok: boolean; at: number } | null;
  audioLevel: number;
  marketplaceTick: number;
}

const emptyInfo: Info = {
  version: "",
  platform: "",
  host: "",
  model: "",
  provider: "",
  effort: "",
  approvals: "smart",
  executionMode: "best-effort",
  sandboxed: false,
  yolo: false,
  contextWindow: 0,
};

const clampSideWidth = (w: number) => Math.max(216, Math.min(360, Number.isFinite(w) ? Math.round(w) : 272));

let state: State = {
  online: null,
  machine: "",
  tuning: null,
  servers: [],
  wsl: false,
  info: emptyInfo,
  mode: "build",
  projects: [],
  defaultId: "",
  home: "",
  current: "",
  blocks: [],
  fresh: 0,
  live: { running: false },
  lastTook: 0,
  dialog: null,
  settingsBg: null,
  errorAlert: null,
  theme: local.get<Theme>("theme", "system"),
  density: local.get<Density>("density", "comfortable"),
  motion: local.get<MotionPref>("motion", "full"),
  lang: local.get<Lang>("lang", "en"),
  sideOpen: false,
  sideCollapsed: local.get<boolean>("sideCollapsed", false),
  sideWidth: clampSideWidth(local.get<number>("sideWidth", 272)),
  planOpen: local.get("planOpen", true),
  changesOpen: local.get("changesOpen", false),
  companionOpen: local.get("companionOpen", false),
  rightTab: "plan",
  changes: null,
  browserView: null,
  browserExpanded: false,
  browserCursor: "default",
  activeThread: "default",
  threads: [],
  update: null,
  unseen: false,
  composerTyping: false,
  composerCaretRatio: 0.5,
  lastTurnResult: null,
  audioLevel: 0,
  marketplaceTick: 0,
};

const listeners = new Set<() => void>();

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function getState(): State {
  return state;
}

export function setState(patch: Partial<State> | ((s: State) => Partial<State>)) {
  const next = typeof patch === "function" ? patch(state) : patch;
  state = { ...state, ...next };
  listeners.forEach((fn) => fn());
}

export function patchLive(fn: (l: Live) => Partial<Live>) {
  setState((s) => ({ live: { ...s.live, ...fn(s.live) } }));
}

export function useStore<T>(select: (s: State) => T): T {
  return useSyncExternalStore(subscribe, () => select(state));
}
