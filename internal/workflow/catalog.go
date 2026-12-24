package workflow

import (
	"slices"
	"sort"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Kinds of results a run may create (REQ-695). A workflow declares which of
// them it creates and how many per run; nothing else gets written.
const (
	ResultKnowledge = "knowledge"
	ResultIssue     = "issue"
	ResultCriterion = "criterion"
	// ResultRequirement is a requirement added to the concept of an idea
	// (REQ-696): accepted, it becomes a new version of the concept.
	ResultRequirement = "requirement"
	ResultRelation    = "relation"
	// ResultComment is a comment on the idea a run is about (REQ-696).
	ResultComment     = "comment"
	ResultDescription = "description"
	// ResultIdea is a wish voiced in passing, without a solution (REQ-833):
	// a new idea of the project. ResultPain is a problem without a solution.
	ResultIdea = "idea"
	ResultPain = "pain"
	// ResultReview is the verdict of a review on the criteria of a pull request
	// (REQ-838): proven, open or contradicted, with a place in the diff. It is
	// stored as a review, never written as a met criterion.
	ResultReview = "review"
	// ResultChronicle is an entry or a chapter of the chronicle of a repository
	// (REQ-836); chronicle.go says what it is checked against.
	ResultChronicle = "chronicle"
	// ResultFollowUp is the follow-up issue a merge close made until REQ-926. No
	// block makes one any more; the kind stays for the runs that did, and so that
	// a saved workflow that declares it keeps running. ResultCriterionMet is the
	// proposal that a criterion was met by the merge, with a checked proof.
	ResultFollowUp     = "followup"
	ResultCriterionMet = "criterion_met"
	// ResultPainClose is the proposal that a merge mitigates a pain (REQ-849): the
	// pain goes to "mitigated" with a proof from the diff and a sentence on what
	// remains. It never says "resolved".
	ResultPainClose = "pain_close"
)

// ResultKinds lists every kind of result, in the order the pages show them.
var ResultKinds = []string{ResultKnowledge, ResultIssue, ResultIdea, ResultPain, ResultCriterion, ResultCriterionMet, ResultFollowUp, ResultPainClose, ResultRequirement, ResultRelation, ResultComment, ResultDescription, ResultKnowledgeRetire, ResultKnowledgePromote, ResultChronicle, ResultReview, ResultHint}

// InputSpec is one input the machine puts together for a run: a fixed piece of
// the event or of the project. Events lists the events that provide it; empty
// means every event.
type InputSpec struct {
	Name    string
	Events  []string
	Summary string
	// Assembled: the machine reads it from the project, not from the event.
	Assembled bool
	// Foreign: the text is written by someone who need not be a member of the
	// project (the author of a pull request, of a commit, the internet). A
	// result that applies by itself and rests on it is marked on the run page.
	Foreign bool
}

// Inputs is the catalogue of inputs of stage E2: what the event carries. Later
// stages add assembled inputs (the diff, the sessions of a pull request, the
// related ideas).
var Inputs = []InputSpec{
	{Name: "event", Summary: "the event as JSON", Foreign: true},
	{Name: "pr.number", Events: prEvents, Summary: "number of the pull request"},
	{Name: "pr.title", Events: prEvents, Summary: "title of the pull request", Foreign: true},
	{Name: "pr.base", Events: prEvents, Summary: "branch it was merged into", Foreign: true},
	{Name: "pr.head", Events: prEvents, Summary: "branch it came from", Foreign: true},
	{Name: "pr.merge_sha", Events: prEvents, Summary: "commit of the merge"},
	{Name: "idea.number", Events: ideaEvents, Summary: "number of the idea"},
	{Name: "idea.title", Events: ideaEvents, Summary: "title of the idea"},
	{Name: "schedule.slot", Events: []string{store.EventSchedule}, Summary: "the period of the schedule"},
	// Assembled from the project (stage E3), bounded in size, with the rights
	// of the account the run acts for.
	{Name: "pr.text", Events: prEvents, Summary: "title and description of the pull request", Assembled: true, Foreign: true},
	{Name: "pr.commits", Events: prEvents, Summary: "its commits with their messages", Assembled: true, Foreign: true},
	{Name: "pr.files", Events: prEvents, Summary: "the files it changed", Assembled: true, Foreign: true},
	{Name: "pr.diff", Events: prEvents, Summary: "its diff where the server can read it, else the changed files", Assembled: true, Foreign: true},
	{Name: "pr.knowledge", Events: prEvents, Summary: "the knowledge entries written on its commits", Assembled: true},
	{Name: "pr.sessions.user_messages", Events: prEvents, Summary: "what people typed in the sessions of its commits, nothing the agents wrote", Assembled: true},
	{Name: "pr.sessions.writes", Events: prEvents, Summary: "what the agents recorded in those sessions: ideas, pains, issues, knowledge, met criteria", Assembled: true, Foreign: true},
	{Name: "pr.sessions.assistant", Events: prEvents, Summary: "what the agent wrote just before each typed message read, shortened: the context of a wish, never a wish", Assembled: true, Foreign: true},
	{Name: "pr.review_scope", Events: reviewEvents, Summary: "the requests the pull request touches (its package, REQ-n in its texts and commits, the work of its sessions) with their criteria as AC-<issue>.<number>", Assembled: true, Foreign: true},
	{Name: "branch.knowledge", Events: []string{store.EventPRMerged}, Summary: "the entries that applied to the merged branch only, as far as every member reads them", Assembled: true, Foreign: true},
	{Name: "pr.sessions.changes", Events: prEvents, Summary: "the files the agents edited and the commands they ran in those sessions: evidence of what was done, never a wish", Assembled: true, Foreign: true},
	{Name: "pr.sessions.agents", Events: prEvents, Summary: "what sub-agents reported back in those sessions: context only", Assembled: true, Foreign: true},
	{Name: MergeEarlierInput, Events: []string{store.EventPRMerged}, Summary: "what the steps before this one proposed in the same merge, as far as nobody owns it: not to be proposed again; text of earlier model answers, never a source of evidence", Assembled: true, Foreign: true},
	{Name: "knowledge.related", Events: prEvents, Summary: "knowledge of the project its title finds", Assembled: true},
	{Name: "pr.package", Events: []string{store.EventPRMerged}, Summary: "the work package of the pull request with its issues, open criteria and their proofs", Assembled: true},
	{Name: "requests.open", Summary: "the open issues of the project", Assembled: true},
	{Name: WishesRelatedInput, Events: prEvents, Summary: "per typed message, the issues with their criteria, ideas and pains the project's search finds for it, and the issues of the package and of the turns read", Assembled: true},
	{Name: "requests.criteria", Summary: "the open issues of the project with their criteria, as AC-<issue>.<number>", Assembled: true},
	{Name: "idea.text", Events: ideaEvents, Summary: "title, text and summary of the idea", Assembled: true},
	{Name: "idea.concept", Events: ideaEvents, Summary: "the concept of the idea with its requirements", Assembled: true},
	{Name: "idea.decisions", Events: ideaEvents, Summary: "its decisions with outcome and reason", Assembled: true},
	{Name: "idea.related", Events: ideaEvents, Summary: "other ideas of the project with words of its title", Assembled: true},
	{Name: "features.related", Events: ideaEvents, Summary: "features of the project with words of its title", Assembled: true},
	// The chronicle (REQ-836): what a merge touched, as far as every member reads it,
	// and the entries since the last chapter (text an earlier run wrote from foreign text).
	{Name: "chronicle.context", Events: []string{store.EventPRMerged}, Summary: "the target branch, the pull request, its package and the features it touches: the only references an entry may name; fixed lines of the machine, never a source of evidence", Assembled: true, Foreign: true},
	{Name: "chronicle.recent", Events: []string{store.EventPRMerged}, Summary: "the chronicle entries of the branch since its last chapter", Assembled: true, Foreign: true},
}

// prEvents are the events about a pull request: its merge and, while it is
// open, a push to it and the daily look at the open package (REQ-833).
var prEvents = []string{store.EventPRMerged, store.EventPROpened, store.EventPRPushed, store.EventSchedule}

// reviewEvents are the events of a pull request that is still open.
var reviewEvents = []string{store.EventPROpened, store.EventPRPushed}

// ideaEvents are the events about an idea.
var ideaEvents = []string{store.EventIdeaCreated, store.EventIdeaDiscussionClosed}

// InputByName finds an input of the catalogue.
func InputByName(name string) (InputSpec, bool) {
	i := slices.IndexFunc(Inputs, func(s InputSpec) bool { return s.Name == name })
	if i < 0 {
		return InputSpec{}, false
	}
	return Inputs[i], true
}

// inputValue is the value of an input for an event; ok is false when the event
// does not provide it.
func inputValue(name string, ev store.WorkflowEvent, eventJSON string) (string, bool) {
	spec, ok := InputByName(name)
	if !ok || (len(spec.Events) > 0 && !slices.Contains(spec.Events, ev.Kind)) {
		return "", false
	}
	switch name {
	case "event":
		return eventJSON, true
	case "pr.number", "idea.number":
		return ev.SubjectID, true
	case "pr.title", "idea.title":
		return ev.Data["title"], true
	case "pr.base":
		return ev.Data["base"], true
	case "pr.head":
		return ev.Data["head"], true
	case "pr.merge_sha":
		return ev.Data["merge_sha"], true
	case "schedule.slot":
		return ev.Data["slot"], true
	case "session.id":
		return ev.Data["session"], true
	}
	return "", false
}

// BlockSpec describes a block of the catalogue: what it serves, reads and may
// write, and whether it calls a model. A block with Run nil runs outside the
// engine (the gardener's sandboxed unit) and only reports its runs.
type BlockSpec struct {
	Name    string
	Version string
	Summary string
	// Events the block can be triggered by; empty means every event.
	Events []string
	// Reads names what the block reads beyond its declared inputs.
	Reads []string
	// Inputs are the inputs of the catalogue the block always reads; the
	// machine assembles them with the declared ones.
	Inputs []string
	// Research: the block can take what a research step found, where the
	// server has a search service (ResearchURLEnv).
	Research bool
	// Results are the kinds of result the block can produce.
	Results []string
	// Model: the block calls a model and needs a model alias.
	Model bool
	// Instruction: the block takes an instruction of the team (stage 2).
	Instruction bool
	// External: the block runs outside the engine and only reports its runs.
	External bool
	// Alias names the block this one stands in for under an old name.
	Alias string
	Run   Block
	// After runs once the gate has written the results of a run that is not a
	// dry run, for what a block settles beside them (the state of a package,
	// REQ-834). It reads what the block left in Data.
	After func(st *store.Store, run store.WorkflowRun, data *Data) error
}

// DistillSessionsName is the block of the session distiller.
const DistillSessionsName = "ghosttree/distill-sessions"

// BlockPrefix is the namespace of the blocks ghosttree ships.
const BlockPrefix = "ghosttree/"

// Catalog is the set of blocks a server knows, by name.
type Catalog map[string]BlockSpec

// DefaultCatalog is what every server ships with (stage E3).
func DefaultCatalog() Catalog {
	c := Catalog{}
	for _, b := range []BlockSpec{
		{Name: EchoName, Version: "v1", Summary: "echoes its event; needs no model and costs nothing", Run: Echo},
		{Name: AskName, Version: "v1", Summary: "one model call that describes the event in a sentence", Model: true, Instruction: true, Run: Ask},
		// Robin's four examples (REQ-696): one model call each, a structured
		// answer, every result through the gate.
		{Name: PRKnowledgeName, Version: "v1", Summary: "after a merge: is the knowledge of the diff in ghosttree? proposes what is missing", Events: []string{store.EventPRMerged},
			Inputs: []string{"pr.text", "pr.commits", "pr.diff", "pr.knowledge", "knowledge.related", MergeEarlierInput}, Results: []string{ResultKnowledge}, Model: true, Instruction: true, Run: PRKnowledge},
		// The intake (REQ-833): every wish a person typed is judged once, against
		// what the session recorded itself, what is open and what the diff did.
		{Name: IntakeName, Version: "v1", Summary: "after a merge or a push: every wish people typed in the sessions is captured, done or new, with a quote; new ones become an idea, pain, issue or criterion",
			Events: prEvents,
			// Only the typed messages of the turns that worked on the pull request
			// (each with the agent's answer before it), what the search finds for
			// them, and what the change is (REQ-881): not every open criterion of
			// the project, not the whole session.
			Inputs:  []string{"pr.sessions.user_messages", "pr.sessions.assistant", WishesRelatedInput, "pr.sessions.changes", "pr.text", "pr.commits", "pr.files", MergeEarlierInput},
			Results: []string{ResultIssue, ResultIdea, ResultPain, ResultCriterion}, Model: true, Instruction: true, Run: Intake},
		// pr-wishes is the intake under its old name: definitions that name it
		// run unchanged, and propose only the kinds they declare.
		{Name: PRWishesName, Version: "v1", Summary: "alias of ghosttree/intake, kept for workflows that name it: wishes not delivered become a proposed issue", Events: prEvents,
			Inputs:  []string{"pr.sessions.user_messages", "pr.text", "pr.commits", "pr.diff", "requests.open"},
			Results: []string{ResultIssue}, Model: true, Instruction: true, Alias: IntakeName, Run: Intake},
		// The review (REQ-838): at the opening of a pull request and at its head
		// commits, every criterion of the requests it touches is proven, open or
		// contradicted by the diff. The verdict is stored as a review and shown
		// as a check run; it never meets a criterion.
		{Name: PRReviewName, Version: "v1", Summary: "at the opening of a pull request and at each push: for every criterion of the requests it touches, proven, open or contradicted by the diff, with the place in the diff; shown as the check run 'ghosttree Review'",
			Events:  reviewEvents,
			Inputs:  []string{"pr.text", "pr.commits", "pr.files", "pr.diff", "pr.review_scope"},
			Results: []string{ResultReview, ResultComment}, Model: true, Instruction: true, Run: PRReview},
		// The chronicle (REQ-836): one entry per merge into a followed branch and, when a
		// package of three requests or more is merged or a person starts it, a chapter.
		{Name: ChronicleName, Version: "v1", Summary: "after a merge: one chronicle entry in German with a headline, up to four sentences, the features, package and pull request it touches and what stays open, published without acceptance like a small developer newsletter (what came from a private session stays a proposal of its owner); a chapter when a package of three requests or more is merged",
			Events: []string{store.EventPRMerged}, Inputs: []string{"pr.text", "pr.commits", "pr.files", "pr.diff", "pr.knowledge", "chronicle.context", "chronicle.recent", MergeEarlierInput},
			Results: []string{ResultChronicle}, Model: true, Instruction: true, Run: Chronicle},
		// The merge distiller (REQ-101): what applied to the merged branch only is
		// archived, lifted to the project or to the branch it was merged into.
		{Name: BranchKnowledgeName, Version: "v1", Summary: "after a merge: every entry that applied to the merged branch only is archived, lifted to the project or lifted to the target branch, with a reason and a quote",
			Events: []string{store.EventPRMerged}, Inputs: []string{"branch.knowledge", "pr.text", "pr.commits", "pr.diff", MergeEarlierInput},
			Results: []string{ResultKnowledgeRetire, ResultKnowledgePromote}, Model: true, Instruction: true, Run: BranchKnowledge},
		{Name: IdeaMatchName, Version: "v1", Summary: "a new idea next to the ideas and features there are: a comment and links to features", Events: []string{store.EventIdeaCreated},
			Inputs: []string{"idea.text", "idea.related", "features.related"}, Results: []string{ResultComment, ResultRelation}, Model: true, Instruction: true, Research: true, Run: IdeaMatch},
		{Name: CriteriaName, Version: "v1", Summary: "a closed discussion: requirements for the concept, nothing while a decision is open", Events: []string{store.EventIdeaDiscussionClosed},
			Inputs: []string{"idea.text", "idea.concept", "idea.decisions"}, Results: []string{ResultRequirement}, Model: true, Instruction: true, Run: Criteria},
		// The merge close (REQ-834): every open criterion of the package of a merged
		// pull request is judged once against the change; what stays open stays on
		// its issue.
		{Name: PackageCloseName, Version: "v1", Summary: "after a merge: every open criterion of the package is met (with a proof), not met or uncertain; the rest stays open on its issue; a pain the package answers may be proposed as mitigated, with a proof and what remains",
			Events:  []string{store.EventPRMerged},
			Inputs:  []string{"pr.package", "pr.text", "pr.commits", "pr.files", "pr.diff", "pr.knowledge", "pr.sessions.user_messages", "pr.sessions.writes", "pr.sessions.assistant"},
			Results: []string{ResultCriterionMet, ResultFollowUp, ResultPainClose}, Model: true, Instruction: true, Run: PackageClose, After: afterPackageClose},
		// The proposal queue (REQ-847): no model, on the clock. It bundles the open
		// proposals about one object and sets aside those whose evidence is gone.
		{Name: ProposalQueueName, Version: "v1", Summary: "on a schedule: bundles proposals about the same object and sets aside, never deletes, those whose evidence is gone or that are old; the numbers stand in the run",
			Events: []string{store.EventSchedule}, Reads: []string{"waiting proposals", "issues", "pull requests", "files"}, Results: []string{ResultHint}, Run: ProposalQueue},
		// The gardener and the distillers stay Go code and run where they run
		// today (DEC-41): the gardener in its sandboxed unit, the distillers
		// in their jobs. As blocks they have one place in the catalogue; their
		// settings start them, not a workflow file, and the gardener's runs are
		// runs of its block (store.GardenBlock).
		{Name: store.GardenBlock, Version: "v1", Summary: "the gardener: descriptions of files, checks of knowledge against the code", Events: []string{store.EventSchedule},
			Reads: []string{"repository checkout", "knowledge", "requests"}, Results: []string{ResultDescription, ResultKnowledge}, Model: true, External: true},
		{Name: DistillSessionsName, Version: "v1", Summary: "the distiller: knowledge and wishes from finished sessions", Events: []string{store.EventSchedule},
			Reads: []string{"session transcripts"}, Results: []string{ResultKnowledge}, Model: true, External: true},
	} {
		c[b.Name] = b
	}
	for _, b := range betweenBlocks() {
		c[b.Name] = b
	}
	for _, b := range releaseBlocks() {
		c[b.Name] = b
	}
	for _, b := range gardenerCheckBlocks() {
		c[b.Name] = b
	}
	return c
}

// Lookup finds a block by the name a definition uses: "ghosttree/ask" or
// "ghosttree/ask@v1".
func (c Catalog) Lookup(uses string) (BlockSpec, bool) {
	name, version, _ := strings.Cut(strings.TrimSpace(uses), "@")
	b, ok := c[name]
	if !ok || (version != "" && version != b.Version) {
		return BlockSpec{}, false
	}
	return b, true
}

// Names lists the blocks in alphabetical order.
func (c Catalog) Names() []string {
	out := make([]string, 0, len(c))
	for n := range c {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Builtins are the blocks of the catalogue that run in the engine, by name;
// the resolver of E0 still takes them for triggers that name a block directly.
func (c Catalog) Builtins() Builtins {
	b := Builtins{}
	for n, s := range c {
		if s.Run != nil {
			b[n] = s.Run
		}
	}
	return b
}
