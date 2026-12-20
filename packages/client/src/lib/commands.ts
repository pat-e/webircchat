export interface SlashCommand {
  name: string;
  usage: string;
  help: string;
}

export const COMMANDS: SlashCommand[] = [
  { name: "join", usage: "/join #channel [key]", help: "Join a channel" },
  { name: "part", usage: "/part [#channel] [reason]", help: "Leave the current or given channel" },
  { name: "msg", usage: "/msg <nick> <message>", help: "Send a private message" },
  { name: "query", usage: "/query <nick> [message]", help: "Open a private conversation" },
  { name: "nick", usage: "/nick <newnick>", help: "Change your nickname" },
  { name: "me", usage: "/me <action>", help: "Send an action" },
  { name: "notice", usage: "/notice <target> <message>", help: "Send a notice" },
  { name: "whois", usage: "/whois <nick>", help: "Look up a user (result appears in *status)" },
  { name: "list", usage: "/list [filter]", help: "List public channels on the server (e.g. /list *anime*)" },
  { name: "topic", usage: "/topic [#channel] [new topic]", help: "Set the channel topic" },
  { name: "kick", usage: "/kick <nick> [reason]", help: "Kick a user (needs op)" },
  { name: "mode", usage: "/mode [target] <modes> [args]", help: "Change channel or user modes" },
  { name: "xdcc", usage: "/xdcc <bot> <pack#>", help: "Queue an XDCC pack from a bot" },
  { name: "clear", usage: "/clear", help: "Clear this buffer's history" },
  { name: "raw", usage: "/raw <line>", help: "Send a raw IRC line" },
];

export const findCommand = (name: string) => COMMANDS.find((c) => c.name === name.toLowerCase());
