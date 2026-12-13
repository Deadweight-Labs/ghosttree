package web

// The navigation of the organization settings (REQ-844): the sections in four groups,
// as GitHub orders its settings, and no two entries with the same name. A group
// that has no entry for the viewer is not there at all: a member sees "General" and
// "Members and permissions", the groups of the owner and the instance admin only
// when there is something in them.

// settingsItem is one entry of the navigation: the id of the section on the page,
// the icon and the catalog key of the name.
type settingsItem struct{ ID, Icon, Key string }

// settingsGroup is a heading of the navigation with its entries.
type settingsGroup struct {
	Key   string
	Items []settingsItem
}

// Nav lists the groups for the viewer; interactive is whether the session is one
// that may change things (the guest links and the invitations need it).
func (v orgsView) Nav(interactive bool) []settingsGroup {
	user := v.Selected.IsUser()
	var general, rights, automation, integrations []settingsItem
	add := func(list *[]settingsItem, ok bool, id, icon, key string) {
		if ok {
			*list = append(*list, settingsItem{ID: id, Icon: icon, Key: key})
		}
	}
	add(&general, true, "general", "gear", "adm.general.org")
	add(&general, len(v.Assign) > 0, "assign", "repo", "adm.assign.title")
	add(&general, v.Explain != nil, "explain", "book", "explain.admin.title")

	add(&rights, !user, "members", "people", "adm.members")
	add(&rights, true, "projects", "repo", "adm.projects")
	add(&rights, v.Owner && interactive && v.GuestLinks && len(v.InviteProjects) > 0, "guests", "lock", "adm.guests")

	add(&automation, v.AI != nil, "ai", "bot", "ai.title")
	add(&automation, v.AIServer != nil, "ai-server", "bot", "ai.server.title")
	add(&automation, v.ModelsOwner, "models", "bot", "models.title")
	add(&automation, v.GardenSet != nil, "gardener", "sprout", "gardener.title")
	add(&automation, v.Garden != nil, "garden", "sprout", "garden.admin.title")
	add(&automation, v.Owner && v.Retention > 0, "workflows", "sprout", "repo.tab.workflows")

	add(&integrations, !user, "sources", "ext", "adm.sources")
	add(&integrations, v.Transcripts != nil, "transcripts", "term", "adm.transcripts.title")

	var out []settingsGroup
	for _, g := range []settingsGroup{
		{Key: "settings.group.general", Items: general},
		{Key: "settings.group.rights", Items: rights},
		{Key: "settings.group.automation", Items: automation},
		{Key: "settings.group.integrations", Items: integrations},
	} {
		if len(g.Items) > 0 {
			out = append(out, g)
		}
	}
	return out
}
