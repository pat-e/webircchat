import { useEffect } from "react";
import { Loader2, WifiOff } from "lucide-react";
import { bootstrap, bufKey, isMutedEntry, retryNow, useStore, visibleUnread } from "./lib/store";
import { ChannelListModal } from "./components/ChannelListModal";
import { DuplicateModal } from "./components/DuplicateModal";
import { ChannelRequestModal } from "./components/ChannelRequestModal";
import { AlertsView } from "./components/AlertsView";
import { ChatView } from "./components/ChatView";
import { DownloadsView } from "./components/DownloadsView";
import { FirstRunModal } from "./components/FirstRunModal";
import { LoginModal } from "./components/LoginModal";
import { NickServModal } from "./components/NickServModal";
import { SearchView } from "./components/SearchView";
import { SettingsView } from "./components/SettingsView";
import { Sidebar } from "./components/Sidebar";
import { TransferBar } from "./components/TransferBar";
import { Toasts, cx } from "./components/ui";

function OfflineBanner() {
  const offline = useStore((s) => s.offline);
  const reason = useStore((s) => s.offlineReason);
  const checking = useStore((s) => s.offlineChecking);
  if (!offline) return null;
  return (
    <div role="status" className="flex shrink-0 flex-wrap items-center justify-center gap-x-3 gap-y-1.5 border-b border-amber-900/60 bg-amber-950/60 px-3 py-2 text-sm text-amber-200">
      <span className="flex items-center gap-2">
        <WifiOff size={16} className="shrink-0" />
        {reason === "shutdown" ? "WebIRCChat is offline (server stopped)" : "WebIRCChat is offline"} — checking again every 10s…
      </span>
      <button
        onClick={() => void retryNow()}
        disabled={checking}
        className="inline-flex items-center gap-1.5 rounded-md border border-amber-800 px-2.5 py-0.5 text-xs font-medium text-amber-100 hover:bg-amber-900/50 disabled:opacity-60"
      >
        {checking && <Loader2 size={12} className="animate-spin" />}
        Retry now
      </button>
    </div>
  );
}

export function App() {
  const view = useStore((s) => s.view);
  const ready = useStore((s) => s.ready);
  const offline = useStore((s) => s.offline);
  const authRequired = useStore((s) => s.authRequired);
  const nickServModal = useStore((s) => s.nickServModal);
  const netStates = useStore((s) => s.netStates);
  const muted = useStore((s) => s.muted);
  const hideAnnounces = useStore((s) => s.prefs.hideAnnounces);

  useEffect(() => {
    void bootstrap();
  }, []);

  // Window title shows unread / mention counts (excluding muted buffers and hidden bot announces).
  useEffect(() => {
    if (offline) {
      document.title = "(offline) webircchat";
      return;
    }
    let unread = 0,
      mentions = 0;
    for (const ns of Object.values(netStates))
      for (const b of ns.buffers) {
        if (isMutedEntry(muted[bufKey(ns.networkId, b.target)])) continue;
        unread += visibleUnread(hideAnnounces, b);
        mentions += b.mentions;
      }
    document.title = mentions ? `(${mentions}!) webircchat` : unread ? `(${unread}) webircchat` : "webircchat";
  }, [netStates, muted, hideAnnounces, offline]);

  if (authRequired)
    return (
      <>
        <LoginModal />
        <Toasts />
      </>
    );

  if (!ready)
    return (
      <div className="flex h-full flex-col">
        <OfflineBanner />
        <div className="grid flex-1 place-items-center text-zinc-500">
          <div className="flex items-center gap-2 text-sm">
            {offline ? (
              "Waiting for the server…"
            ) : (
              <>
                <Loader2 className="animate-spin" size={18} /> Connecting to webircchat…
              </>
            )}
          </div>
        </div>
        <Toasts />
      </div>
    );

  // Downloads and Search stay mounted (just hidden) so pasted text and results survive tab switches.
  const pane = (id: string) => cx("min-h-0 min-w-0 flex-1 flex-col", view === id ? "flex" : "hidden");
  return (
    <div className="flex h-full flex-col bg-zinc-950">
      <OfflineBanner />
      <div className="flex min-h-0 flex-1">
        <Sidebar />
        <main className="flex min-h-0 min-w-0 flex-1 flex-col">
          <div className={pane("chat")}>
            <ChatView />
          </div>
          <div className={pane("downloads")}>
            <DownloadsView />
          </div>
          <div className={pane("search")}>
            <SearchView />
          </div>
          {view === "alerts" && <AlertsView />}
          <div className={pane("settings")}>{view === "settings" && <SettingsView />}</div>
        </main>
      </div>
      <TransferBar />
      <ChannelListModal />
      <ChannelRequestModal />
      <DuplicateModal />
      <FirstRunModal />
      {nickServModal && <NickServModal key={nickServModal.networkId} {...nickServModal} />}
      <Toasts />
    </div>
  );
}
