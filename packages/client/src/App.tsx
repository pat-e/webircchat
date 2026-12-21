import { useEffect } from "react";
import { Loader2 } from "lucide-react";
import { bootstrap, bufKey, isMutedEntry, useStore, visibleUnread } from "./lib/store";
import { ChannelListModal } from "./components/ChannelListModal";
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

export function App() {
  const view = useStore((s) => s.view);
  const ready = useStore((s) => s.ready);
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
    let unread = 0,
      mentions = 0;
    for (const ns of Object.values(netStates))
      for (const b of ns.buffers) {
        if (isMutedEntry(muted[bufKey(ns.networkId, b.target)])) continue;
        unread += visibleUnread(hideAnnounces, b);
        mentions += b.mentions;
      }
    document.title = mentions ? `(${mentions}!) webircchat` : unread ? `(${unread}) webircchat` : "webircchat";
  }, [netStates, muted, hideAnnounces]);

  if (authRequired)
    return (
      <>
        <LoginModal />
        <Toasts />
      </>
    );

  if (!ready)
    return (
      <div className="grid h-full place-items-center text-zinc-500">
        <div className="flex items-center gap-2 text-sm">
          <Loader2 className="animate-spin" size={18} /> Connecting to webircchat…
        </div>
        <Toasts />
      </div>
    );

  // Downloads and Search stay mounted (just hidden) so pasted text and results survive tab switches.
  const pane = (id: string) => cx("min-h-0 min-w-0 flex-1 flex-col", view === id ? "flex" : "hidden");
  return (
    <div className="flex h-full flex-col bg-zinc-950">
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
      <FirstRunModal />
      {nickServModal && <NickServModal key={nickServModal.networkId} {...nickServModal} />}
      <Toasts />
    </div>
  );
}
