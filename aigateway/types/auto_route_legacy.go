package types

// messageOverrides records the original flattened messages only where protocol
// adapters differ. Re-splitting those messages preserves the original last-user
// boundary, including turns that were previously dropped entirely.
type messageOverrides map[int]AutoRouteMessage

func (o *messageOverrides) replace(index int, old AutoRouteMessage) {
	if *o == nil {
		*o = make(messageOverrides)
	}
	(*o)[index] = old
}

type autoRouteMessageSlots struct {
	system           string
	history, current []AutoRouteMessage
}

func (o messageOverrides) split(messages []AutoRouteMessage) AutoRouteInput {
	slots, needsLegacySplit := splitAutoRouteMessages(messages, false)
	input := AutoRouteInput{SystemPrompt: slots.system, History: slots.history, CurrentInput: slots.current}
	if len(o) > 0 || needsLegacySplit {
		for i, old := range o {
			messages[i] = old
		}
		old, _ := splitAutoRouteMessages(messages, true)
		input.legacyMessages = &old
	}
	return input
}

func (in AutoRouteInput) HasLegacyMessages() bool { return in.legacyMessages != nil }

func (in AutoRouteInput) LegacyMessages() (string, []AutoRouteMessage, []AutoRouteMessage) {
	if m := in.legacyMessages; m != nil {
		return m.system, m.history, m.current
	}
	return in.SystemPrompt, in.History, in.CurrentInput
}
