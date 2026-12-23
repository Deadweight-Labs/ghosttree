package store

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var writerMethodClasses = map[string]string{
	"AddRawDict":                     "write",
	"RecordToolUses":                 "write",
	"RecordContextLog":               "write",
	"DeliveryReport":                 "read",
	"SignalReport":                   "read",
	"ToolReportSince":                "read",
	"ContextUseReport":               "read",
	"DomainMetrics":                  "read",
	"JudgeDeliveries":                "administrative",
	"ToolUseStats":                   "read",
	"RawDictSample":                  "read",
	"TranscriptStats":                "read",
	"ReplaceVanishedEvidence":        "write",
	"RemoveAutoEvidence":             "write",
	"MigrateOwners":                  "administrative",
	"GardenSettingsAll":              "read",
	"SaveAIConnection":               "write",
	"DeleteAIConnection":             "write",
	"ImportFileAIConnection":         "write",
	"AIConnectionKey":                "read",
	"ServerAIConnections":            "read",
	"AIConnectionsFor":               "read",
	"AIRelease":                      "read",
	"SetAIRelease":                   "write",
	"SetAIGrant":                     "write",
	"DeleteAIGrant":                  "write",
	"LendAIConnection":               "write",
	"RevokeAILoan":                   "write",
	"AILoansOf":                      "read",
	"SetAIAlias":                     "write",
	"DeleteAIAlias":                  "write",
	"ServerAIAliases":                "read",
	"AIAliasesFor":                   "read",
	"AICapsOf":                       "read",
	"SetAICap":                       "write",
	"IssueAIRunToken":                "write",
	"RevokeAIRunTokens":              "write",
	"AIRunOfToken":                   "read",
	"AIRouteFor":                     "read",
	"AITestRoute":                    "read",
	"MarkAIRunCap":                   "write",
	"RecordAICall":                   "write",
	"ReserveAICall":                  "write",
	"SettleAICall":                   "write",
	"ReleaseAICall":                  "write",
	"ResealAIKeys":                   "write",
	"AIReleaseDefaultCap":            "read",
	"GardenRunModel":                 "read",
	"AIRunUsageOf":                   "read",
	"AICostReportOf":                 "read",
	"AICostReportFor":                "read",
	"RecordWorkflowEvent":            "write",
	"SaveWorkflowDef":                "write",
	"SetWorkflowDefEnabled":          "write",
	"WorkflowDefsIn":                 "read",
	"WorkflowDefByName":              "read",
	"WorkflowDefVersions":            "read",
	"AliasReach":                     "read",
	"GardenActivity":                 "read",
	"GardenEnabledFor":               "read",
	"GardenFallback":                 "read",
	"PullRequestBranches":            "read",
	"LastWorkflowRuns":               "read",
	"WorkflowModelAliases":           "read",
	"WorkflowPolicyFor":              "read",
	"WorkflowPolicyOfProject":        "read",
	"WorkflowPRInput":                "read",
	"HeldFromMembers":                "read",
	"OpenRequestTitles":              "read",
	"FeatureProjectOf":               "read",
	"ProjectInstallation":            "read",
	"IdeaDiscussionClosure":          "read",
	"SetWorkflowPolicy":              "write",
	"RecordWorkflowResult":           "write",
	"WorkflowResultsOf":              "read",
	"WorkflowResultsBefore":          "read",
	"WorkflowEventCost":              "read",
	"MergeEventOf":                   "read",
	"WorkflowResultByID":             "read",
	"WorkflowResultOfNote":           "read",
	"SettleWorkflowResult":           "write",
	"OpenWorkflowResults":            "read",
	"WorkflowRunSubject":             "read",
	"PullRequestState":               "read",
	"GhostPathGone":                  "read",
	"ParkWorkflowResult":             "write",
	"RestoreWorkflowResult":          "write",
	"SetWorkflowResultBundle":        "write",
	"WorkflowProposalStats":          "read",
	"WorkflowCapUsage":               "read",
	"WorkflowMonthCap":               "read",
	"AddInboxHint":                   "write",
	"InboxHintsOf":                   "read",
	"ReadInboxHint":                  "write",
	"OrgOwnerAccounts":               "read",
	"ProposalReviewers":              "read",
	"WorkflowRunAccount":             "read",
	"MarkWorkflowRunVersion":         "write",
	"PrincipalOfRunToken":            "read",
	"WorkflowEventByID":              "read",
	"WorkflowWorkPending":            "read",
	"SetWorkflowTrigger":             "write",
	"SetWorkflowTriggerAsOperator":   "administrative",
	"WorkflowTriggersOf":             "read",
	"DispatchWorkflowEvents":         "write",
	"EmitWorkflowSchedules":          "write",
	"ClaimWorkflowRun":               "write",
	"FinishWorkflowRun":              "write",
	"RerunWorkflowRun":               "write",
	"StartWorkflowRun":               "write",
	"RecordWorkflowDryResult":        "write",
	"WorkflowDryResultsOf":           "read",
	"WorkflowBalanceOf":              "read",
	"WorkflowBalanceTotals":          "read",
	"WorkflowProposedWishes":         "read",
	"SetWorkflowBalance":             "write",
	"OverridePRGate":                 "write",
	"OpenPullRequestsIn":             "read",
	"PRReviewsToSync":                "read",
	"PRReviewsOf":                    "read",
	"PRReviewByID":                   "read",
	"SetPRReviewPublished":           "write",
	"SetPRReviewNotes":               "write",
	"PRReviewOfRun":                  "read",
	"BeginPRReview":                  "write",
	"RequestsWorkedBy":               "read",
	"FinishPRReview":                 "write",
	"PRReviewOverrides":              "read",
	"PRReviewOverridden":             "read",
	"PRHeadSHA":                      "read",
	"SetPRBot":                       "write",
	"PRBot":                          "read",
	"PRGateFor":                      "read",
	"FailStalePRReviews":             "write",
	"SkipOrphanPRReviews":            "write",
	"SetWorkflowVerdicts":            "write",
	"WorkflowVerdictsOf":             "read",
	"SetPackageClose":                "write",
	"PackageCloseFollowUpOpen":       "read",
	"CriterionIDOf":                  "read",
	"OpenRequiredCriteria":           "read",
	"PainCloseProposed":              "read",
	"CoveredKnowledge":               "read",
	"KnowledgeAnchoredTo":            "read",
	"OpenRequestCriteria":            "read",
	"MergedPullRequestsIn":           "read",
	"AbandonWorkflowRuns":            "write",
	"SettleOpenAICalls":              "write",
	"WorkflowRunActor":               "read",
	"AbandonStaleWorkflowRuns":       "write",
	"StaleWorkflowRuns":              "read",
	"WorkflowSchedulesDue":           "read",
	"WorkflowCostSince":              "read",
	"WorkflowRunsIn":                 "read",
	"WorkflowRunByID":                "read",
	"WorkflowProposalsWaiting":       "read",
	"WorkflowProposalsWaitingFor":    "read",
	"SetWorkflowRunPrivate":          "write",
	"WorkflowRunPrivateOwners":       "read",
	"SessionOwnerID":                 "read",
	"WorkflowNoteOwner":              "read",
	"ReleaseWorkflowResult":          "write",
	"ReleaseWorkflowNote":            "write",
	"WorkflowCheckinSeen":            "read",
	"WorkflowSeenSeq":                "read",
	"OpenWorkPackages":               "read",
	"PackageEarliest":                "read",
	"WorkPackageOfPR":                "read",
	"PackageRequestSessionIDs":       "read",
	"PackageSessionIDs":              "read",
	"OrgSessionShareOf":              "read",
	"SetOrgSessionShare":             "write",
	"RecordWorkflowCheckin":          "write",
	"RecordWorkflowSeen":             "write",
	"SessionLastSeq":                 "read",
	"ReadSessionBefore":              "read",
	"WorkflowSeenOfSession":          "read",
	"UnassignedPending":              "read",
	"SetUnassignedPending":           "write",
	"PackagesOfRequest":              "read",
	"QueueWorkflowPartRun":           "write",
	"WorkflowCheckinOf":              "read",
	"WorkflowSettingsFor":            "read",
	"EndedSessionWork":               "read",
	"SessionHandoverFacts":           "read",
	"WaitingQuestions":               "read",
	"WaitingTasks":                   "read",
	"StuckAgents":                    "read",
	"ClosablePackages":               "read",
	"UnconfirmedTasks":               "read",
	"CountOldWorkNotes":              "read",
	"ClearOldWorkNotes":              "write",
	"DeferredDecisions":              "read",
	"NewIssuesAndPains":              "read",
	"SessionIdleDue":                 "read",
	"EmitSessionIdle":                "write",
	"SessionRefPrivate":              "read",
	"SetWorkflowSettings":            "write",
	"PurgeWorkflowRunTexts":          "write",
	"UndoGardenGhost":                "write",
	"GardenSettingsFor":              "read",
	"SetGardenSettings":              "write",
	"SetOrgFollowGitHub":             "write",
	"ReassignProject":                "write",
	"ReassignProjectAsOperator":      "administrative",
	"ClaimContestedAsOperator":       "administrative",
	"DecideHeldEntry":                "write",
	"HeldEntries":                    "read",
	"GardenDue":                      "read",
	"GardenSpent":                    "read",
	"StartGardenRun":                 "write",
	"FinishGardenRun":                "write",
	"GardenRuns":                     "read",
	"RecordGardenAuto":               "write",
	"GardenAutoLog":                  "read",
	"GardenAutoByID":                 "read",
	"SystemResultAuto":               "read",
	"DistillProjects":                "read",
	"DuplicateOfOpenProposal":        "read",
	"SettleSystemResultOfNote":       "write",
	"RecordDistillRun":               "write",
	"GardenAutoNoted":                "read",
	"MarkGardenAutoUndone":           "write",
	"OpenGardenerNotes":              "read",
	"RecordApplyFailure":             "write",
	"ClearApplyFailure":              "write",
	"ApplyFailure":                   "read",
	"CloseOutdatedProposal":          "write",
	"ReopenOutdatedProposal":         "write",
	"ClosedResultOfNote":             "read",
	"ObjectExists":                   "read",
	"UndoMetCriterion":               "write",
	"RestoreGardenGhost":             "write",
	"SupersededLinks":                "read",
	"UndoSupersede":                  "write",
	"GardenMergeOf":                  "read",
	"RevertGardenMerge":              "write",
	"FinishGardenUndo":               "write",
	"WithdrawInboxHints":             "write",
	"CorrectKnowledge":               "write",
	"RestoreKnowledgeVersion":        "write",
	"ClaimWorkflowResult":            "write",
	"UnclaimWorkflowResult":          "write",
	"GardenAutoPage":                 "read",
	"GardenAutoProjects":             "read",
	"GardenAutoUndone":               "read",
	"GardenAutoCountSince":           "read",
	"GardenReadAt":                   "read",
	"UserNamespace":                  "read",
	"EnsureUserNamespace":            "write",
	"OrgSlugTarget":                  "read",
	"MovedProject":                   "read",
	"AllOwners":                      "read",
	"NamespaceNotices":               "read",
	"MarkNamespaceNoticesSeen":       "write",
	"AccountKind":                    "read",
	"AccountLanguage":                "read",
	"SetAccountLanguage":             "write",
	"SetAccountKindAsOperator":       "write",
	"OrgServices":                    "read",
	"OrgViewerKind":                  "read",
	"ClaimContested":                 "write",
	"PendingTakeovers":               "read",
	"PendingHandovers":               "read",
	"ConsentHandover":                "write",
	"TakeOverProject":                "write",
	"MirrorGitHubOrg":                "write",
	"OrgAvatarLogin":                 "read",
	"SourceByInstallation":           "read",
	"GitHubInstallations":            "read",
	"ProjectCollaborators":           "read",
	"ShareMachine":                   "write",
	"ShareMachineAsOperator":         "write",
	"UnshareMachine":                 "write",
	"UnshareMachineAsOperator":       "write",
	"SetMachineOwnerOrg":             "write",
	"SetMachineOwnerOrgAsOperator":   "write",
	"ShareEntry":                     "write",
	"UnshareEntry":                   "write",
	"MachinesFor":                    "read",
	"MachineFor":                     "read",
	"MachineRefs":                    "read",
	"EntryShareOrgs":                 "read",
	"MachineOwnerOrgID":              "read",
	"CreateLabel":                    "write",
	"UpdateLabel":                    "write",
	"DeleteLabel":                    "write",
	"AssignLabel":                    "write",
	"UnassignLabel":                  "write",
	"LabelByID":                      "read",
	"LabelsAvailable":                "read",
	"LabelsOfOrg":                    "read",
	"LabelNamed":                     "read",
	"LabelsFor":                      "read",
	"SaveTopic":                      "write",
	"DeleteTopic":                    "write",
	"TopicsOf":                       "read",
	"SavePreset":                     "write",
	"DeletePreset":                   "write",
	"PresetByID":                     "read",
	"PresetsFor":                     "read",
	"IdeaByID":                       "read",
	"ObjectFacts":                    "read",
	"AddRelation":                    "write",
	"DecideRelation":                 "write",
	"RevokeRelation":                 "write",
	"SetGroupVolatility":             "write",
	"RelationsOf":                    "read",
	"RelationEvents":                 "read",
	"RelationByID":                   "read",
	"GroupOf":                        "read",
	"GroupByID":                      "read",
	"AddCriterion":                   "write",
	"UpdateKnowledgeFromWeb":         "write",
	"ThreadEvents":                   "read",
	"PackageRef":                     "read",
	"PackageByID":                    "read",
	"PackageForBranch":               "read",
	"PackageForPR":                   "read",
	"BranchRelationRequests":         "read",
	"CreatePackage":                  "write",
	"AddPackageRequests":             "write",
	"RemovePackageRequest":           "write",
	"UpdatePackage":                  "write",
	"ImportBranchRelations":          "write",
	"ReopenCriterion":                "write",
	"RunbookRefByID":                 "read",
	"RunbookRefByScope":              "read",
	"RunbookCandidates":              "read",
	"RunbookRefsIn":                  "read",
	"RunbookView":                    "read",
	"RunbookHistory":                 "read",
	"RunbookSummary":                 "read",
	"RunbookRuns":                    "read",
	"RunbookProposals":               "read",
	"RunbookProposalByID":            "read",
	"RunbookTriggerable":             "read",
	"WriteRunbook":                   "write",
	"ApproveRunbookVersion":          "write",
	"RecordRunbookRun":               "write",
	"DecideRunbookProposal":          "write",
	"AllowRunbook":                   "write",
	"RevokeRunbookAllowance":         "write",
	"RunbookAllowed":                 "read",
	"RunbookAllowedVersions":         "read",
	"CreateOrg":                      "write",
	"CreateNamedProject":             "write",
	"SetOrgRole":                     "write",
	"RemoveOrgMember":                "write",
	"SetDefaultOrg":                  "write",
	"EnsureProject":                  "write",
	"ClaimProject":                   "write",
	"MoveProject":                    "write",
	"ForceMoveProject":               "write",
	"ClaimDistilledRequest":          "write",
	"RenameOrg":                      "write",
	"RenameOrgAsAdmin":               "write",
	"CreateInvitation":               "write",
	"CreateProjectInvitation":        "write",
	"ClaimAndInviteProject":          "write",
	"ConnectSource":                  "write",
	"ConnectSourceWithInstallation":  "write",
	"SyncInstallationRepos":          "write",
	"RenameInstallationRepo":         "write",
	"DisconnectSource":               "write",
	"ClaimPrefix":                    "write",
	"ReleasePrefix":                  "write",
	"ImportSourceRepos":              "write",
	"SetProjectVisibility":           "write",
	"RevokeInvitation":               "write",
	"AcceptInvitation":               "write",
	"InviteLocal":                    "write",
	"SetProjectRole":                 "write",
	"RemoveProjectRole":              "write",
	"ProjectRole":                    "read",
	"OwnAgents":                      "read",
	"SetSessionShared":               "write",
	"SetSessionVisibility":           "write",
	"IndexSession":                   "administrative",
	"IndexSessionContext":            "administrative",
	"IndexBackfillStep":              "write",
	"RunIndexBackfill":               "administrative",
	"RepairIndexGaps":                "administrative",
	"IndexProgress":                  "read",
	"BrowseSessions":                 "read",
	"SearchTranscripts":              "read",
	"ReadPoolSize":                   "read",
	"AcquireSearchSlot":              "administrative",
	"AcquireSearchSlotFor":           "administrative",
	"TokenEvents":                    "read",
	"ExternalModelsFor":              "read",
	"ProjectAllowsExternalModels":    "read",
	"SetExternalModels":              "write",
	"MarkPoolWait":                   "read",
	"ResetRelevanceCache":            "administrative",
	"QueueContextDeliveries":         "administrative",
	"AcquireBackgroundSlot":          "administrative",
	"WithContext":                    "administrative",
	"SessionWindow":                  "read",
	"SessionHits":                    "read",
	"SessionOutline":                 "read",
	"AgentWorkFor":                   "read",
	"SessionRunStates":               "read",
	"SessionLinks":                   "read",
	"SessionByPublicID":              "read",
	"AccountRoles":                   "read",
	"ProjectWriters":                 "read",
	"RegressionGapsVisible":          "read",
	"RequestRef":                     "read",
	"CountOpenRequestsFor":           "read",
	"CountRequests":                  "read",
	"CountRequestMatches":            "read",
	"InterruptedWorkFor":             "read",
	"RequestHandoffs":                "read",
	"SessionIsShared":                "read",
	"RequestSightingSessions":        "read",
	"RequestWorkSession":             "read",
	"KnowledgeRef":                   "read",
	"MigrationProject":               "read",
	"Access":                         "administrative",
	"SetAccessMode":                  "administrative",
	"AccessEnforced":                 "administrative",
	"AccessCounters":                 "administrative",
	"EffectiveAgentRole":             "read",
	"MessageAuthority":               "read",
	"SenderRolesInProject":           "read",
	"GrantableRoles":                 "read",
	"RoleGrantors":                   "read",
	"ListProjectMembers":             "read",
	"ProjectByID":                    "read",
	"OrgOwnerPrincipal":              "read",
	"OrgByRef":                       "read",
	"ListOrgs":                       "read",
	"OrgRole":                        "read",
	"ListOrgMembers":                 "read",
	"ProjectByRemote":                "read",
	"ListProjects":                   "read",
	"ListClaimableProjects":          "read",
	"ListSourceRepos":                "read",
	"ListSources":                    "read",
	"ListOrgPrefixes":                "read",
	"ProjectShared":                  "read",
	"ListInvitations":                "read",
	"PreviewInvitation":              "read",
	"InvitationCovered":              "read",
	"OpenProjectInvitation":          "read",
	"PreviewOrgInvitation":           "read",
	"ListOrgMembersFor":              "read",
	"ClaimMachine":                   "write",
	"ReleaseMachine":                 "write",
	"NoteMachineSeen":                "write",
	"TransferMachine":                "write",
	"MachineClaimable":               "read",
	"ResolveMachineName":             "read",
	"ListMachines":                   "read",
	"ListSessionsOwned":              "read",
	"ListSessionsVisible":            "read",
	"AddEvidence":                    "write",
	"ApplyGardenerCheck":             "write",
	"UndoGardenerCheck":              "write",
	"GardenerCheckOfNote":            "read",
	"GardenerCheckCountSince":        "read",
	"GardenerCheckLog":               "read",
	"OpenGardenerProposals":          "read",
	"GhostPathEverSeen":              "read",
	"EntryHeldBack":                  "read",
	"ReleaseKnowledge":               "write",
	"KnowledgeUsageSpread":           "read",
	"DuplicateReports":               "read",
	"MeasureKnowledge":               "read",
	"AddPerson":                      "write",
	"PrincipalValid":                 "read",
	"AddAccount":                     "write",
	"SetOwnName":                     "write",
	"SetAccountGitHub":               "write",
	"ClearAccountGitHub":             "write",
	"SetAccountGitHubVerified":       "write",
	"AccountByGitHubID":              "read",
	"RecordCIResult":                 "write",
	"CIResultsAt":                    "read",
	"SetSourceMemberCompare":         "write",
	"ReplaceSourceMembers":           "write",
	"ApplyGitHubMemberEvent":         "write",
	"MemberCompare":                  "read",
	"AccountGitHub":                  "read",
	"NameLocked":                     "read",
	"CreateAccountCode":              "write",
	"EnsureBootstrapCode":            "write",
	"LoginIdentity":                  "write",
	"BootstrapLocal":                 "write",
	"RedeemLoginLink":                "write",
	"RedeemLoginLinkDevice":          "write",
	"CodeKindFor":                    "read",
	"PreviewJoin":                    "read",
	"LoginLinkAllowed":               "read",
	"LoginLinkRestricted":            "read",
	"PasswordHash":                   "read",
	"PasswordLogin":                  "read",
	"WelcomeCards":                   "read",
	"PeekChallenge":                  "read",
	"SpentConfirmLink":               "read",
	"LoginLinkPreview":               "read",
	"PendingEmail":                   "read",
	"IssueLoginChallenge":            "write",
	"IssueConfirmChallenge":          "write",
	"IssueMemberLoginLink":           "write",
	"IssueWebLoginLink":              "write",
	"BeginJoinByMail":                "write",
	"RedeemChallenge":                "write",
	"DismissWelcome":                 "write",
	"SetPassword":                    "write",
	"HasIdentities":                  "read",
	"InviteNameFree":                 "read",
	"AccountActive":                  "read",
	"CreateToken":                    "write",
	"CreateDeviceToken":              "write",
	"Device":                         "administrative",
	"Join":                           "administrative",
	"ListAllTokens":                  "read",
	"TokenByID":                      "read",
	"RevokeToken":                    "write",
	"CreateWebSession":               "write",
	"ExtendWebSession":               "write",
	"DeleteWebSession":               "write",
	"DeleteWebSessionsOf":            "write",
	"RelabelWebSessions":             "write",
	"WebSession":                     "read",
	"WebSessionAlive":                "read",
	"SetPasswordAndDropSessions":     "write",
	"PruneWebSessions":               "write",
	"ReserveInviteMail":              "write",
	"RevokeOwnToken":                 "write",
	"AccountByName":                  "read",
	"AccountByPrincipalID":           "read",
	"ListAccounts":                   "read",
	"ListTokens":                     "read",
	"AddRequestRelation":             "write",
	"AppendChunkBatches":             "write",
	"AppendChunks":                   "write",
	"AppendCoordMessage":             "write",
	"ApplyCoordRetention":            "write",
	"ApplyRequestDistillation":       "write",
	"ApplySessionDistillation":       "write",
	"ApplyStaleness":                 "write",
	"ArchiveGhostFiles":              "write",
	"Authenticate":                   "read",
	"AuthenticatePrincipal":          "read",
	"AuthenticateScopedPrincipal":    "read",
	"CreateGardenSessionToken":       "write",
	"ProjectRolesByName":             "read",
	"BackfillObservedAt":             "write",
	"Backup":                         "administrative",
	"BeginMigration":                 "write",
	"BilledTranscriptChars":          "read",
	"BranchBoundKnowledge":           "read",
	"CanReadProjectRoom":             "read",
	"CanonicalizeScopes":             "write",
	"Close":                          "administrative",
	"CloseDistillBatch":              "write",
	"CompleteMigration":              "write",
	"CompleteRequest":                "write",
	"CompletedDocumentArtifacts":     "read",
	"CompletedMigrationArtifacts":    "read",
	"CoordinationFor":                "administrative",
	"CoordinationPublicFor":          "administrative",
	"ContextSnapshot":                "read",
	"ContextSnapshotAccess":          "read",
	"ContextSnapshotEntries":         "read",
	"ClaimCoordDelivery":             "write",
	"TouchCoordAgentPoll":            "write",
	"CoordAgentPollDue":              "read",
	"SessionOwnedBy":                 "read",
	"SessionForeignTo":               "read",
	"SessionExternalByID":            "read",
	"OriginFor":                      "read",
	"SessionAreas":                   "read",
	"SessionResults":                 "read",
	"SessionBalanceRaw":              "read",
	"SessionOutcomeCounts":           "read",
	"IdeaEditsOf":                    "read",
	"SessionFiles":                   "read",
	"SessionActivity":                "read",
	"SessionAnswer":                  "read",
	"BackfillOrigins":                "write",
	"RecordActor":                    "write",
	"BackfillActors":                 "write",
	"ActorsOf":                       "read",
	"ActorOf":                        "read",
	"ActorStatHits":                  "read",
	"SessionsByIDs":                  "read",
	"SessionModels":                  "read",
	"OwnSessionByExternal":           "read",
	"ReactionRowID":                  "read",
	"AgentForSession":                "read",
	"AgentSessionID":                 "read",
	"OwnerAccountID":                 "read",
	"CoordAgentOwner":                "read",
	"CoordCursor":                    "read",
	"CoordRoomMembers":               "read",
	"CoordRoomMemberships":           "read",
	"CoordRoomMembershipEvents":      "read",
	"CoordRoomsFor":                  "read",
	"CoordRoomsForPrincipal":         "read",
	"CoordDeliveryState":             "read",
	"CoordEventsAfter":               "read",
	"CoordInjectedMessages":          "read",
	"CoordMessageMentions":           "read",
	"CoordMessageWindow":             "read",
	"CoordMessageRefs":               "read",
	"CoordMessagesSince":             "read",
	"CoordReadState":                 "read",
	"CoordPeers":                     "read",
	"CountOpenRequests":              "read",
	"CountPendingWithoutProject":     "read",
	"CreateContextSnapshot":          "write",
	"CreateCoordGroup":               "write",
	"CreateDocument":                 "write",
	"CreateRequest":                  "write",
	"CreateThread":                   "write",
	"DB":                             "administrative",
	"DistillBatchItems":              "read",
	"DistillBatchUsage":              "read",
	"DistillCost":                    "read",
	"DocumentByID":                   "read",
	"DocumentBySlug":                 "read",
	"DocumentRevision":               "read",
	"DocumentRevisions":              "read",
	"DocumentHeads":                  "read",
	"DocumentMovedFrom":              "read",
	"Documents":                      "read",
	"DropRequest":                    "write",
	"EndStandingInstruction":         "write",
	"EnsureCoordRoom":                "write",
	"EvidenceFor":                    "read",
	"FinishRequestWork":              "write",
	"GhostFileByPath":                "read",
	"GhostFileChain":                 "read",
	"GhostFileHistory":               "read",
	"GhostFilesForDelivery":          "write",
	"GhostFilesForDeliveryAt":        "write",
	"GhostFileAt":                    "read",
	"GhostFilesUnderAt":              "read",
	"RecordPullRequest":              "write",
	"PullRequestBriefOf":             "read",
	"PullRequestOf":                  "read",
	"PullRequestList":                "read",
	"RecordPullCommits":              "write",
	"RecordSessionGitEvents":         "write",
	"SessionsForPull":                "read",
	"SessionsForCommit":              "read",
	"SessionsForRequest":             "read",
	"SessionCommits":                 "read",
	"SessionsWithOwners":             "read",
	"SessionLinePRs":                 "read",
	"ProjectSessionsSeenSince":       "read",
	"RecordCommitDetails":            "write",
	"SetNotify":                      "write",
	"SetSessionShareDefault":         "write",
	"ShareOwnSessions":               "write",
	"CountOwnPrivateSessions":        "read",
	"SessionShareDefault":            "read",
	"SessionShareSettings":           "read",
	"NotifyOff":                      "read",
	"ChronicleBranches":              "read",
	"ChronicleList":                  "read",
	"ChronicleSinceChapter":          "read",
	"ObjectWatched":                  "read",
	"OpenWorkflowResultsOfKind":      "read",
	"RepoWatchOf":                    "read",
	"ChronicleVersions":              "read",
	"ChroniclePRExists":              "read",
	"PullsMergedInto":                "read",
	"ChronicleWithdrawn":             "read",
	"PullTextOf":                     "read",
	"ReleaseCarriesOnlyMerged":       "read",
	"ChronicleByID":                  "read",
	"ChronicleDeliveries":            "read",
	"SetRepoWatch":                   "write",
	"InsertChronicle":                "write",
	"EditChronicle":                  "write",
	"RetireChronicle":                "write",
	"SetObjectWatch":                 "write",
	"MarkChronicleSeen":              "write",
	"ConfirmChronicle":               "write",
	"CommitsNeedingDetails":          "read",
	"SaveAnswerOptions":              "write",
	"PullSyncTargets":                "read",
	"PullLastenheft":                 "read",
	"SetRepoVisibility":              "write",
	"RepoPrivate":                    "read",
	"LastenheftTargets":              "read",
	"LastenheftTargetFor":            "read",
	"LastenheftPublished":            "read",
	"LastenheftCheckRunID":           "read",
	"MarkLastenheftPublished":        "write",
	"LastenheftSectionDigest":        "read",
	"MarkLastenheftSection":          "write",
	"PullsWithoutCommits":            "read",
	"GhostFilesUnder":                "read",
	"GhostHistoryCount":              "read",
	"GhostReviewsUnder":              "read",
	"ProjectBranches":                "read",
	"TaskStepMarks":                  "read",
	"BranchLineage":                  "read",
	"HandoffCoordRooms":              "write",
	"JoinCoordRoom":                  "write",
	"ImportDocument":                 "write",
	"InsertDocumentMigration":        "write",
	"InsertKnowledge":                "write",
	"InsertMigrated":                 "write",
	"InterruptedWork":                "read",
	"KnowledgeByID":                  "read",
	"KnowledgeForActivatedContext":   "read_with_best_effort",
	"KnowledgeForActivatedPreview":   "read",
	"KnowledgeForContext":            "read_with_best_effort",
	"KnowledgeForProject":            "read",
	"KnowledgeWindow":                "read",
	"BrowseKnowledge":                "read",
	"BrowseKnowledgeIn":              "read",
	"CriteriaProgress":               "read",
	"ProjectActivity":                "read",
	"HiddenTasks":                    "read",
	"KnowledgeHistory":               "read",
	"KnowledgeMoves":                 "read",
	"KnowledgeClosure":               "read",
	"KnowledgeRetirements":           "read",
	"RetireKnowledge":                "write",
	"InsertKnowledgeSuperseding":     "write",
	"SupersedeKnowledge":             "write",
	"KnowledgeTitlesForPrompt":       "read",
	"KnowledgeVisibleToDistillation": "read",
	"KnowledgeCosines":               "read",
	"KnowledgeUnusedSince":           "read",
	"KnowledgeUsage":                 "read",
	"LatestThreadSummary":            "read",
	"LatestCoordEventSequence":       "read",
	"ListContextSnapshots":           "read",
	"ListSessions":                   "read",
	"LinkThread":                     "write",
	"LeaveCoordRoom":                 "write",
	"MarkCoordDelivery":              "write",
	"MarkCoordRead":                  "write",
	"MarkCoordUnread":                "write",
	"MayReadThread":                  "read",
	"MayReadCoordRoom":               "read",
	"MigrationEvidenceForKnowledge":  "read",
	"MoveGhostFile":                  "write",
	"OpenDistillBatches":             "read",
	"OldestCoordEventSequence":       "read",
	"OrphanGhostFiles":               "read",
	"PatchDocument":                  "write",
	"PendingDistillationSize":        "read",
	"PendingKnowledge":               "read",
	"PrepareGhostArchive":            "read",
	"PreviewCanonicalizeScopes":      "write",
	"PrincipalByName":                "read",
	"ProbeRelevance":                 "read",
	"PushRevision":                   "write",
	"PromoteMessagesToThread":        "write",
	"PutGhostFile":                   "write",
	"PathActivitySince":              "read",
	"PutGhostReview":                 "write",
	"PutGhostInventory":              "write",
	"GhostInventoryOf":               "read",
	"AddGhostExemption":              "write",
	"RevokeGhostExemption":           "write",
	"SeedGhostExemptions":            "write",
	"GhostExemptionsOf":              "read",
	"GhostExemptionsSeeded":          "read",
	"SetGhostExemptionsPaused":       "write",
	"RequestStatesOf":                "read",
	"PutStandingInstruction":         "write",
	"PutThreadOutcome":               "write",
	"PutThreadSummary":               "write",
	"ReadSession":                    "read",
	"RecordDistillBatch":             "write",
	"RecordDistillBatchUsage":        "write",
	"RecordPathActivity":             "write",
	"Recurrence":                     "read",
	"RegisterCoordAgent":             "write",
	"RegressionGaps":                 "read",
	"ReleaseDistillations":           "write",
	"RelevantKnowledge":              "read_with_best_effort",
	"RelevantFor":                    "read_with_best_effort",
	"ClaimContextDeliveries":         "write",
	"RemoveRequestRelation":          "write",
	"RequestByID":                    "read",
	"RequestQuotes":                  "read",
	"RequestSightings":               "read",
	"RequestTitlesForPrompt":         "read",
	"RuntimeStats":                   "administrative",
	"SearchAllKnowledge":             "read",
	"SearchGhostFiles":               "read",
	"SearchGhostFilesWith":           "read",
	"SearchPainsWith":                "read",
	"SearchDocuments":                "read",
	"SearchRequestsWith":             "read",
	"SearchRequestsWithContext":      "read",
	"SearchKnowledge":                "read_with_best_effort",
	"SearchKnowledgeForContext":      "read_with_best_effort",
	"SearchKnowledgeWith":            "read_with_best_effort",
	"UpsertKnowledgeEmbedding":       "write",
	"UpsertEmbedding":                "write",
	"TouchEmbeddings":                "write",
	"RecordEmbedFailure":             "write",
	"PurgeEmbeddings":                "write",
	"EmbeddingDue":                   "read",
	"EmbeddingStatus":                "read",
	"SetEmbedJobState":               "write",
	"TouchKnowledgeEmbeddings":       "write",
	"TouchSessionEmbeddings":         "write",
	"DropEmbeddings":                 "write",
	"RecordEmbeddingFailure":         "write",
	"KnowledgeEmbeddingDue":          "read",
	"KnowledgeEmbeddingStatus":       "read",
	"EvidenceQueries":                "read",
	"RequestQueries":                 "read",
	"RecordKnowledgeSearchHits":      "best_effort",
	"SetEmbedder":                    "administrative",
	"EmbedSearches":                  "administrative",
	"EmbedSearchStats":               "administrative",
	"EmbedderConfigured":             "administrative",
	"SearchRequestSessions":          "read",
	"SearchRequests":                 "read",
	"ActiveWorkOnRequests":           "read",
	"RequestPriorities":              "read",
	"SearchThreads":                  "read",
	"SearchThreadsFor":               "read",
	"SplitThread":                    "write",
	"StandingInstructions":           "read",
	"SearchSessions":                 "read",
	"SearchSessionsVisible":          "read",
	"SearchSessionsWith":             "read",
	"SessionTitleQueries":            "read",
	"SessionByID":                    "read",
	"SessionPathActivity":            "read",
	"SessionDistillationExists":      "read",
	"SessionRaw":                     "read",
	"SessionsPendingDistillation":    "read",
	"SetActivation":                  "write",
	"SetContextSnapshotAccess":       "write",
	"SetCoordCursor":                 "write",
	"SetCoordWorkNote":               "write",
	"SetCriterionState":              "write",
	"SetRegressionCover":             "write",
	"SetKnowledgeEverywhere":         "write",
	"RebuildProjectAffinity":         "write",
	"TiedBroadKnowledge":             "read",
	"BroadTriage":                    "read",
	"TriageLogDays":                  "read",
	"GardenerAccountID":              "read",
	"GardenerAccount":                "read",
	"SetGardenerAccount":             "write",
	"ClearGardenerAccount":           "write",
	"IsGardenerPrincipal":            "read",
	"WrittenByGardener":              "read",
	"Explanation":                    "read",
	"SaveExplanation":                "write",
	"SaveAgentExplanation":           "administrative",
	"AddLLMUsage":                    "write",
	"LLMUsageOn":                     "read",
	"LLMUsageMonth":                  "read",
	"LLMUsageRecent":                 "read",
	"GardenChecks":                   "read",
	"SaveGardenCheck":                "write",
	"GardenCheckSummary":             "read",
	"ExplanationCounts":              "read",
	"ExplainSource":                  "read",
	"ExplainCandidates":              "read",
	"RecordExplainBatch":             "write",
	"ReserveExplainBatch":            "write",
	"ActivateExplainBatch":           "write",
	"OpenExplainBatches":             "read",
	"PendingExplainBatchItems":       "read",
	"FinishExplainBatchItem":         "write",
	"CloseExplainBatch":              "write",
	"ExplainBatchBlocked":            "read",
	"ExplainBatched":                 "read",
	"ExplainCreatedAt":               "read",
	"SetThreadArchived":              "write",
	"SetThreadState":                 "write",
	"StartRequestWork":               "write",
	"ThreadByID":                     "read",
	"ThreadLinks":                    "read",
	"ThreadOutcomes":                 "read",
	"ThreadSources":                  "read",
	"ThreadsForObjectAs":             "read",
	"ThreadsForObject":               "read",
	"ToolCallsPerProject":            "read",
	"TouchMachine":                   "best_effort",
	"TouchThread":                    "write",
	"TouchToken":                     "best_effort",
	"TokenUseTrackingSince":          "read",
	"TokenIdleEnd":                   "read",
	"UnbindBranchScope":              "write",
	"UpdateKnowledge":                "write",
	"UpdateKnowledgeBy":              "write",
	"UpdateCoordGroup":               "write",
	"UpdateRequest":                  "write",
	"CreateThreadByRole":             "write",
	"MoveKnowledge":                  "write",
	"RescopeBranchKnowledge":         "write",
	"BranchKnowledge":                "read",
	"LastMergeOfHead":                "read",
	"ReactivateRetiredKnowledge":     "write",
	"WorkflowWaitingKnowledgeIDs":    "read",
	"MoveRequest":                    "write",
	"UpsertSession":                  "write",
	"RequestAgentControl":            "write",
	"ResumeAgentControl":             "write",
	"RecordControlEvent":             "write",
	"ActiveAgentControl":             "read",
	"LatestAgentControl":             "read",
	"AgentControlHistory":            "read",
	"MayControlAgent":                "read",
	"MayResumeAgentControl":          "read",
	"AgentControlGap":                "read",
	"PainByID":                       "read",
	"TaskByID":                       "read",
	"ListHumanTasks":                 "read",
	"WaitingTasksFor":                "read",
}

type writerSource struct {
	methods   map[string]*ast.FuncDecl
	functions map[string]*ast.FuncDecl
}

func parseWriterSource(t *testing.T, paths map[string]string) writerSource {
	t.Helper()
	out := writerSource{map[string]*ast.FuncDecl{}, map[string]*ast.FuncDecl{}}
	for path, source := range paths {
		var input any
		if source != "" {
			input = source
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, input, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Recv == nil {
				out.functions[fn.Name.Name] = fn
				continue
			}
			recv := fn.Recv.List[0].Type
			if ptr, ok := recv.(*ast.StarExpr); ok {
				recv = ptr.X
			}
			if id, ok := recv.(*ast.Ident); ok && id.Name == "Store" {
				out.methods[fn.Name.Name] = fn
			}
		}
	}
	return out
}

func TestWriterInventoryRejectsBypasses(t *testing.T) {
	cases := []struct{ name, source, class string }{
		{"new_public_method", `func(s *Store) Surprise() { s.db.Exec("DELETE FROM sessions") }`, ""},
		{"write_inside_route", `func(s *Store) Write() { if s.writer != nil { s.db.Exec("DELETE FROM sessions"); return queueWrite(s,nil,nil) } }`, "write"},
		{"hidden_prelude", `func(s *Store) Write() { hidden(s); if s.writer != nil { return queueWrite(s,nil,nil) } }; func hidden(s *Store) { s.db.Exec("DELETE FROM sessions") }`, "write"},
		{"missing_queue", `func(s *Store) Write() { s.db.Exec("DELETE FROM sessions") }`, "write"},
		{"mutation_before_queue", `func(s *Store) Write() { s.db.Exec("DELETE FROM sessions"); if s.writer != nil { return queueWrite(s,nil,nil) } }`, "write"},
		{"fallthrough", `func(s *Store) Write() { if s.writer != nil { queueWrite(s,nil,nil) }; s.db.Exec("DELETE FROM sessions") }`, "write"},
		{"missing_reader", `func(s *Store) Read() { s.db.Query("SELECT 1") }`, "read"},
		{"read_reaches_write", `func(s *Store) Read() { if s.reader != nil { return s.reader.Read() }; return s.mutate() }; func(s *Store) mutate() { s.db.Exec("DELETE FROM sessions") }`, "read"},
		{"query_returning_write", `func(s *Store) Read() { if s.reader != nil { return s.reader.Read() }; return s.db.QueryRow("INSERT INTO sessions VALUES(1) RETURNING id") }`, "read"},
		{"free_helper_write", `func(s *Store) Read() { if s.reader != nil { return s.reader.Read() }; return hidden(s.db) }; func hidden(db *sql.DB) { db.Exec("DELETE FROM sessions") }`, "read"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			classes := map[string]string{}
			if tc.class != "" {
				if tc.class == "write" {
					classes["Write"] = tc.class
				} else {
					classes["Read"] = tc.class
				}
			}
			src := parseWriterSource(t, map[string]string{"fixture.go": "package store;" + tc.source})
			if got := inspectWriterInventory(src, classes); len(got) == 0 {
				t.Fatal("unsafe runtime entry was accepted")
			}
		})
	}
}

func TestRuntimeStoreWriterInventory(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, path := range paths {
		if !strings.HasSuffix(path, "_test.go") {
			sources[path] = ""
		}
	}
	for _, issue := range inspectWriterInventory(parseWriterSource(t, sources), writerMethodClasses) {
		t.Error(issue)
	}
}

func inspectWriterInventory(src writerSource, classes map[string]string) []string {
	var issues []string
	for name, fn := range src.methods {
		if !ast.IsExported(name) {
			continue
		}
		class, ok := classes[name]
		if !ok {
			issues = append(issues, name+": unclassified public Store method")
			continue
		}
		field := ""
		switch class {
		case "write":
			field = "writer"
		case "read", "read_with_best_effort":
			field = "reader"
		case "best_effort":
			field = "bookkeeper"
		case "administrative":
			continue
		default:
			issues = append(issues, name+": unknown classification")
			continue
		}
		if !hasRuntimeRoute(fn, field) {
			issues = append(issues, name+": missing early terminating "+field+" route")
		}
		if field == "reader" {
			if bad := unsafeRead(src, fn, map[*ast.FuncDecl]bool{}); bad != "" {
				issues = append(issues, name+": read reaches "+bad)
			}
		}
	}
	for name := range classes {
		if src.methods[name] == nil {
			issues = append(issues, name+": stale inventory entry")
		}
	}
	for _, name := range []string{"bumpUsage", "TouchMachine", "TouchToken"} {
		if fn := src.methods[name]; fn != nil && !hasRuntimeRoute(fn, "bookkeeper") {
			issues = append(issues, name+": best-effort bypass")
		}
	}
	return issues
}

func storeReceiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List[0].Names) == 0 {
		return ""
	}
	return fn.Recv.List[0].Names[0].Name
}

func isField(expr ast.Expr, receiver, field string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == receiver && sel.Sel.Name == field
}

func hasRuntimeRoute(fn *ast.FuncDecl, field string) bool {
	receiver := storeReceiver(fn)
	for _, stmt := range fn.Body.List {
		if branch, ok := stmt.(*ast.IfStmt); ok && branch.Init == nil && branch.Else == nil {
			cond, ok := branch.Cond.(*ast.BinaryExpr)
			if ok && cond.Op == token.NEQ && isField(cond.X, receiver, field) {
				nilID, ok := cond.Y.(*ast.Ident)
				if !ok || nilID.Name != "nil" || len(branch.Body.List) == 0 {
					return false
				}
				if _, ok := branch.Body.List[len(branch.Body.List)-1].(*ast.ReturnStmt); !ok {
					return false
				}
				routed := false
				ast.Inspect(branch.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if id, ok := call.Fun.(*ast.Ident); ok && field == "writer" {
						routed = routed || id.Name == "queueValue" || id.Name == "queueWrite" || id.Name == "queueContextValue"
					}
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && isField(sel.X, receiver, field) {
						switch field {
						case "reader":
							routed = routed || sel.Sel.Name == fn.Name.Name
						case "writer":
							routed = routed || sel.Sel.Name == "admitChunks"
						case "bookkeeper":
							routed = routed || sel.Sel.Name == "coalesceUsage" || sel.Sel.Name == "coalesceMachine" || sel.Sel.Name == "coalesceToken"
						}
					}
					return true
				})
				return routed && runtimeBranchUsesOnlyDispatch(branch.Body, receiver, field)
			}
		}
		used := usesStoreReceiver(stmt, receiver)
		if used {
			return false
		}
	}
	return false
}

func usesStoreReceiver(node ast.Node, receiver string) bool {
	used := false
	ast.Inspect(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == receiver {
			used = true
		}
		return !used
	})
	return used
}

func runtimeBranchUsesOnlyDispatch(node ast.Node, receiver, field string) bool {
	safe := true
	ast.Inspect(node, func(n ast.Node) bool {
		if !safe {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			exempt := -1
			approved := false
			if target, ok := call.Fun.(*ast.Ident); ok && field == "writer" {
				switch target.Name {
				case "queueWrite", "queueValue":
					exempt, approved = 0, true
				case "queueContextValue":
					exempt, approved = 1, true
				}
			}
			if target, ok := call.Fun.(*ast.SelectorExpr); ok && isField(target.X, receiver, field) {
				approved = (field == "reader") || (field == "writer" && (target.Sel.Name == "admitChunks" || target.Sel.Name == "reject")) || (field == "bookkeeper" && (target.Sel.Name == "coalesceUsage" || target.Sel.Name == "coalesceMachine" || target.Sel.Name == "coalesceToken"))
			}
			if approved {
				for i, arg := range call.Args {
					if i == exempt {
						id, ok := arg.(*ast.Ident)
						safe = safe && ok && id.Name == receiver
					} else {
						safe = safe && !usesStoreReceiver(arg, receiver)
					}
				}
				return false
			}
		}
		if id, ok := n.(*ast.Ident); ok && id.Name == receiver {
			safe = false
		}
		return safe
	})
	return safe
}

func unsafeRead(src writerSource, fn *ast.FuncDecl, seen map[*ast.FuncDecl]bool) string {
	if seen[fn] {
		return ""
	}
	seen[fn] = true
	receiver := storeReceiver(fn)
	var bad string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if bad != "" {
			return false
		}
		if literal, ok := n.(*ast.BasicLit); ok && literal.Kind == token.STRING {
			value, _ := strconv.Unquote(literal.Value)
			sql := strings.ToUpper(strings.TrimSpace(value))
			for _, prefix := range []string{"INSERT INTO ", "INSERT OR ", "UPDATE ", "DELETE FROM ", "REPLACE INTO ", "CREATE TABLE ", "ALTER TABLE "} {
				if strings.HasPrefix(sql, prefix) {
					bad = fn.Name.Name + " mutating SQL"
					return false
				}
			}
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var next *ast.FuncDecl
		switch target := call.Fun.(type) {
		case *ast.Ident:
			next = src.functions[target.Name]
		case *ast.SelectorExpr:
			if target.Sel.Name == "Exec" || target.Sel.Name == "ExecContext" {
				bad = fn.Name.Name + "." + target.Sel.Name
				return false
			}
			if id, ok := target.X.(*ast.Ident); ok && receiver != "" && id.Name == receiver {
				if target.Sel.Name == "recordKnowledgeUse" || target.Sel.Name == "recordKnowledgeSearchHit" || target.Sel.Name == "bumpUsage" {
					return true
				}
				if class := writerMethodClasses[target.Sel.Name]; class == "write" || class == "administrative" || class == "best_effort" {
					bad = target.Sel.Name
					return false
				}
				next = src.methods[target.Sel.Name]
			}
		}
		if next != nil {
			bad = unsafeRead(src, next, seen)
		}
		return bad == ""
	})
	return bad
}

func TestRuntimeDBEscapeGuard(t *testing.T) {
	allowed := map[string]map[string]int{
		"cmd/ctx/serve.go":                      {"runServer": 3},
		"internal/storebench/sqlite_current.go": {"executeOn": 1, "sqliteSettings": 1, "sqliteVersion": 1},
		"internal/storebench/sqlite_queued.go":  {"Stats": 1},
		"internal/storebench/verify.go":         {"verifySQLite": 1, "migrationArtifacts": 1, "verifyTableCounts": 1, "verifySQLiteIntegrity": 2},
	}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") && path != root {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			owner := "package"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				owner = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "DB" {
					return true
				}
				if allowed[relative][owner] <= 0 {
					t.Errorf("unreviewed DB escape at %s (%s)", fset.Position(sel.Pos()), owner)
				} else {
					allowed[relative][owner]--
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, functions := range allowed {
		for name, remaining := range functions {
			if remaining != 0 {
				t.Error(fmt.Sprintf("stale DB escape allowlist: %s %s: %d", path, name, remaining))
			}
		}
	}
}
