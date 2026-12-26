package chat

func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	out := make([]T, len(s))
	copy(out, s)
	return out
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	out := make([]T, len(s))
	copy(out, s)
	return out
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (t ToolItem) DeepCopy() ToolItem {
	c := t
	c.Diff = cloneSlice(t.Diff)
	c.Citations = cloneSlice(t.Citations)
	return c
}

func cloneToolPtr(t *ToolItem) *ToolItem {
	if t == nil {
		return nil
	}
	c := t.DeepCopy()
	return &c
}

func (g GoalCard) DeepCopy() GoalCard {
	c := g
	c.Todos = cloneSlice(g.Todos)
	return c
}

func cloneGoalPtr(g *GoalCard) *GoalCard {
	if g == nil {
		return nil
	}
	c := g.DeepCopy()
	return &c
}

func (o OrchestrationCard) DeepCopy() OrchestrationCard {
	c := o
	c.Agents = cloneSlice(o.Agents)
	return c
}

func cloneOrchPtr(o *OrchestrationCard) *OrchestrationCard {
	if o == nil {
		return nil
	}
	c := o.DeepCopy()
	return &c
}

func cloneAgentPtr(a *AgentInfo) *AgentInfo {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

func cloneUsagePtr(u *UsageStats) *UsageStats {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

// DeepCopy returns an independent deep copy of the ChatItem.
func (it ChatItem) DeepCopy() ChatItem {
	c := it
	c.Tool = cloneToolPtr(it.Tool)
	c.Goal = cloneGoalPtr(it.Goal)
	c.Orchestration = cloneOrchPtr(it.Orchestration)
	c.Agent = cloneAgentPtr(it.Agent)
	c.Attachments = cloneSlice(it.Attachments)
	c.Citations = cloneSlice(it.Citations)
	c.Links = cloneSlice(it.Links)
	c.Meta = cloneMap(it.Meta)
	c.Usage = cloneUsagePtr(it.Usage)
	return c
}

func (iv InteractionView) DeepCopy() InteractionView {
	c := iv
	c.Options = cloneSlice(iv.Options)
	c.Toggles = cloneSlice(iv.Toggles)
	c.Actions = cloneSlice(iv.Actions)
	return c
}

func cloneChatItems(items []ChatItem) []ChatItem {
	out := make([]ChatItem, len(items))
	for i, it := range items {
		out[i] = it.DeepCopy()
	}
	return out
}

func cloneInteractionViews(ivs []InteractionView) []InteractionView {
	out := make([]InteractionView, len(ivs))
	for i, iv := range ivs {
		out[i] = iv.DeepCopy()
	}
	return out
}

func (s Snapshot) DeepCopy() Snapshot {
	c := s
	c.Items = cloneChatItems(s.Items)
	c.AvailableModels = nonNilSlice(s.AvailableModels)
	c.ThinkingLevels = nonNilSlice(s.ThinkingLevels)
	c.ActiveGoal = cloneGoalPtr(s.ActiveGoal)
	c.Steering = nonNilSlice(s.Steering)
	c.Followups = nonNilSlice(s.Followups)
	c.SteerTargets = nonNilSlice(s.SteerTargets)
	c.PendingInteractions = cloneInteractionViews(s.PendingInteractions)
	c.Sessions = nonNilSlice(s.Sessions)
	c.Branches = nonNilSlice(s.Branches)
	c.Theme = s.Theme
	c.Theme.Vars = cloneMap(s.Theme.Vars)
	if c.Theme.Vars == nil {
		c.Theme.Vars = map[string]string{}
	}
	c.PluginHotkeys = nonNilSlice(s.PluginHotkeys)
	c.RecentModals = cloneSlice(s.RecentModals)
	return c
}

// cloneSnapshot returns the wire-shaped deep copy with tail-100 items and
// OldestCursor set for the retained items (spec §10.5 step 4).
func (s Snapshot) cloneSnapshot() Snapshot {
	c := s.DeepCopy()
	tail, oldest := snapshotTailWindow(c.Items)
	c.Items = tail
	c.OldestCursor = oldest
	return c
}

// DeepCopyViewModel returns a full deep copy of the current view state (all
// retained items, not tail-cut). Equivalent to ViewModel.
func (p *Projector) DeepCopyViewModel() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.DeepCopy()
}
