package a2a

import (
	"cmp"
	"encoding/json"
)

// taskWords is what a task of peer_send's is doing
// (extension.Extension.TaskWords): the conversation whose message it is
// working on, as <peer>/<conversation>.
//
// The main agent's background note lists it as any task of its own. What
// a created peer itself started is a task of that peer's agent, and is in
// no note of the main agent's.
func taskWords(tool string, args json.RawMessage) string {
	if tool == AgentSendTool {
		return agentWords(args)
	}
	var a sendArgs
	if tool != SendTool || json.Unmarshal(args, &a) != nil || a.Peer == "" {
		return ""
	}
	return a.Peer + "/" + cmp.Or(a.Conversation, DefaultConversation)
}
