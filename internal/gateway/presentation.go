package gateway

import "github.com/featheragent/featheragent/internal/agent"

const presentationMessageLimit = 64
const presentationContentBudget = 1 << 20

func presentationMessages(messages []agent.Message) []agent.Message {
	start := len(messages)
	size := 0

	for start > 0 && len(messages)-start < presentationMessageLimit {
		m := messages[start-1]
		n := len(m.Role) + len(m.Content) + len(m.ToolCallID) + 128

		for _, c := range m.ToolCalls {
			n += len(c.ID) + len(c.Name) + len(c.Arguments) + 128
		}

		if n > presentationContentBudget-size {
			break
		}

		size += n
		start--
	}

	return append([]agent.Message(nil), messages[start:]...)
}

func presentationEvent(event Event) Event {
	switch event.Event.Type {
	case agent.EventContextSnapshot, agent.EventContextCompacted:
		event.Event.Messages = presentationMessages(event.Event.Messages)
	}
	return event
}
