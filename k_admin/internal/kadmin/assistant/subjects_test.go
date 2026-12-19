package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestSubjectManageValidationStrictSchemaAndReservedNames(t *testing.T) {
	valid, err := ValidateSubjectManageRequest(SubjectManageRequest{Action: SubjectActionList})
	if err != nil || valid.Action != SubjectActionList {
		t.Fatalf("list validation = %#v err=%v", valid, err)
	}
	created, err := ValidateSubjectManageRequest(SubjectManageRequest{Action: SubjectActionCreate, Name: "  数学  "})
	if err != nil || created.Name != "数学" {
		t.Fatalf("create validation = %#v err=%v", created, err)
	}
	reordered, err := ValidateSubjectManageRequest(SubjectManageRequest{Action: SubjectActionReorder, Name: "数学", Target: "英语"})
	if err != nil || reordered.Position != SubjectPositionBefore {
		t.Fatalf("reorder default position = %#v err=%v", reordered, err)
	}
	moved, err := ValidateSubjectManageRequest(SubjectManageRequest{Action: SubjectActionMove, ConversationID: "conv_0123456789abcdef0123456789abcdef", Target: "Default Workspace"})
	if err != nil || moved.Target != GlobalWorkspace {
		t.Fatalf("move workspace alias normalization = %#v err=%v", moved, err)
	}

	for _, reserved := range []string{"global", "GLOBAL", "Global", "默认工作区", "default workspace", "Default Workspace", "DEFAULT WORKSPACE"} {
		if _, err := validateSubjectName(reserved); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("reserved name %q error = %v, want ErrInvalidInput", reserved, err)
		}
		if _, err := ValidateProfile(Profile{Subjects: []string{reserved}}); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("profile reserved name %q error = %v, want ErrInvalidProfile", reserved, err)
		}
	}
	for _, invalid := range []string{"", "   ", strings.Repeat("课", MaxSubjectRunes+1), "bad\nname", "bad\xffname"} {
		if _, err := validateSubjectName(invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid name %q error = %v, want ErrInvalidInput", invalid, err)
		}
	}
	if name, err := validateSubjectName(strings.Repeat("课", MaxSubjectRunes)); err != nil || runeCount(name) != MaxSubjectRunes {
		t.Fatalf("max length boundary rejected: %q %v", name, err)
	}

	invalidRequests := []SubjectManageRequest{
		{},
		{Action: "unknown"},
		{Action: SubjectActionList, Name: "数学"},
		{Action: SubjectActionCreate},
		{Action: SubjectActionCreate, Name: "数学", NewName: "高等数学"},
		{Action: SubjectActionCreate, Name: "数学", Target: "英语"},
		{Action: SubjectActionRename, Name: "数学"},
		{Action: SubjectActionRename, Name: "数学", NewName: "高等数学", Position: "before"},
		{Action: SubjectActionDelete, Name: "数学", ConversationID: "conv_0123456789abcdef0123456789abcdef"},
		{Action: SubjectActionReorder, Name: "数学", Target: "英语", Position: "middle"},
		{Action: SubjectActionReorder, Name: "数学", Target: "英语", ConversationID: "conv_0123456789abcdef0123456789abcdef"},
		{Action: SubjectActionReorder, Name: "数学"},
		{Action: SubjectActionMove, Target: "数学"},
		{Action: SubjectActionMove, ConversationID: "conv_0123456789abcdef0123456789abcdef", Name: "数学"},
		{Action: SubjectActionMove, ConversationID: "conv_0123456789abcdef0123456789abcdef", Position: "after"},
		{Action: SubjectActionMove, ConversationID: " bad id "},
		{Action: SubjectActionMove, ConversationID: "conv_0123456789abcdef0123456789abcdef", Target: "bad\tname"},
	}
	for index, request := range invalidRequests {
		if _, err := ValidateSubjectManageRequest(request); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid subject request %d (%#v) error = %v, want ErrInvalidInput", index, request, err)
		}
	}
}

func TestSubjectManageOwnerIsolationPreservesProfileAndRejectsUnknown(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	base := Profile{
		Major: "软件工程", Grade: "本科", Subjects: []string{"数学", "英语"},
		Goal: "通过考试", Preferences: map[string]any{"language": "zh", "showSteps": true},
	}
	if _, err := store.SaveProfile(7, base); err != nil {
		t.Fatalf("SaveProfile owner7: %v", err)
	}
	if _, err := store.SaveProfile(8, Profile{Major: "物理", Subjects: []string{"物理"}}); err != nil {
		t.Fatalf("SaveProfile owner8: %v", err)
	}
	conversation, err := store.CreateConversation(7, "数学复习", "数学")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	listed, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionList})
	if err != nil || listed.Workspace != GlobalWorkspace || listed.Changed != "" || listed.MovedConversations != 0 ||
		len(listed.Profile.Subjects) != 2 || listed.Conversations == nil || len(listed.Conversations) != 1 {
		t.Fatalf("list response = %#v err=%v", listed, err)
	}
	if listed.Profile.Major != base.Major || listed.Profile.Grade != base.Grade || listed.Profile.Goal != base.Goal ||
		listed.Profile.Preferences["language"] != "zh" || listed.Profile.Preferences["showSteps"] != true {
		t.Fatalf("list dropped profile fields: %#v", listed.Profile)
	}
	otherList, err := store.ManageSubjects(8, SubjectManageRequest{Action: SubjectActionList})
	if err != nil || len(otherList.Profile.Subjects) != 1 || otherList.Profile.Subjects[0] != "物理" || len(otherList.Conversations) != 0 {
		t.Fatalf("owner8 list leaked owner7 state: %#v err=%v", otherList, err)
	}

	created, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: " 化学 "})
	if err != nil || created.Workspace != "化学" || created.Changed != "化学" || created.MovedConversations != 0 ||
		len(created.Profile.Subjects) != 3 || created.Profile.Subjects[2] != "化学" || created.Profile.Revision != 2 ||
		created.Profile.Major != base.Major || created.Profile.Goal != base.Goal || created.Profile.Preferences["language"] != "zh" {
		t.Fatalf("create response = %#v err=%v", created, err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "数学"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate create error = %v, want ErrInvalidInput", err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "global"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("reserved create error = %v, want ErrInvalidInput", err)
	}

	renamed, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "数学", NewName: "高等数学"})
	if err != nil || renamed.Changed != "高等数学" || renamed.Workspace != "高等数学" || renamed.MovedConversations != 1 ||
		renamed.Profile.Subjects[0] != "高等数学" || renamed.Profile.Subjects[1] != "英语" || renamed.Profile.Revision != 3 ||
		renamed.Profile.Major != base.Major || renamed.Profile.Preferences["showSteps"] != true ||
		len(renamed.Conversations) != 1 || renamed.Conversations[0].Workspace != "高等数学" ||
		renamed.Conversations[0].ID != conversation.ID || renamed.Conversations[0].Version != 2 {
		t.Fatalf("rename response = %#v err=%v", renamed, err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "数学", NewName: "数学二"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown error = %v, want ErrNotFound", err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "高等数学", NewName: "英语"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("rename duplicate error = %v, want ErrInvalidInput", err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "global", NewName: "默认"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("rename default workspace error = %v, want ErrInvalidInput", err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionDelete, Name: "默认工作区"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("delete default workspace error = %v, want ErrInvalidInput", err)
	}

	moved, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: "英语"})
	if err != nil || moved.Workspace != "英语" || moved.Changed != "" || moved.MovedConversations != 1 ||
		moved.Profile.Revision != 3 || moved.Profile.Major != base.Major ||
		len(moved.Conversations) != 1 || moved.Conversations[0].Workspace != "英语" {
		t.Fatalf("move response = %#v err=%v", moved, err)
	}
	if _, err := store.ManageSubjects(8, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: GlobalWorkspace}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner move error = %v, want ErrNotFound", err)
	}
	afterCrossOwner, err := store.GetConversation(7, conversation.ID)
	if err != nil || afterCrossOwner.Workspace != "英语" {
		t.Fatalf("cross-owner move mutated conversation: %#v err=%v", afterCrossOwner, err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: "未知科目"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("move unknown target error = %v, want ErrNotFound", err)
	}

	deleted, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionDelete, Name: "英语"})
	if err != nil || deleted.Workspace != GlobalWorkspace || deleted.Changed != "英语" || deleted.MovedConversations != 1 ||
		len(deleted.Profile.Subjects) != 2 || deleted.Profile.Subjects[0] != "高等数学" || deleted.Profile.Subjects[1] != "化学" ||
		deleted.Profile.Major != base.Major || deleted.Profile.Goal != base.Goal ||
		deleted.Profile.Preferences["language"] != "zh" || len(deleted.Conversations) != 1 ||
		deleted.Conversations[0].Workspace != GlobalWorkspace {
		t.Fatalf("delete response = %#v err=%v", deleted, err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionDelete, Name: "英语"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeated delete unknown error = %v, want ErrNotFound", err)
	}
	afterDelete, err := store.GetConversation(7, conversation.ID)
	if err != nil || afterDelete.State != ConversationStateIdle || afterDelete.Workspace != GlobalWorkspace {
		t.Fatalf("delete removed or failed to move conversation: %#v err=%v", afterDelete, err)
	}
}

func TestSubjectManageLimitsReorderIdempotencyAndMoveBoundaries(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	eleven := make([]string, 0, MaxSubjectsCount-1)
	for index := 0; index < MaxSubjectsCount-1; index++ {
		eleven = append(eleven, "科目"+strings.Repeat("A", index+1))
	}
	if _, err := store.SaveProfile(7, Profile{Subjects: eleven}); err != nil {
		t.Fatalf("setup 11 subjects: %v", err)
	}
	twelfth, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "第十二"})
	if err != nil || len(twelfth.Profile.Subjects) != MaxSubjectsCount || twelfth.Profile.Revision != 2 {
		t.Fatalf("12th subject boundary = %#v err=%v", twelfth, err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "第十三"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("13th subject error = %v, want ErrInvalidInput", err)
	}

	moveConn := newFakeConn()
	moveStore := mustStore(t, moveConn)
	if _, err := moveStore.SaveProfile(7, Profile{Subjects: []string{"A", "B", "C", "D"}}); err != nil {
		t.Fatal(err)
	}
	first, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "D", Target: "A"})
	if err != nil || strings.Join(first.Profile.Subjects, ",") != "D,A,B,C" || first.Profile.Revision != 2 ||
		first.Workspace != "A" || first.Changed != "D" || first.MovedConversations != 0 {
		t.Fatalf("reorder before = %#v err=%v", first, err)
	}
	second, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "D", Target: "B", Position: "after"})
	if err != nil || strings.Join(second.Profile.Subjects, ",") != "A,B,D,C" || second.Profile.Revision != 3 {
		t.Fatalf("reorder after = %#v err=%v", second, err)
	}
	idempotent, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "A", Target: "B"})
	if err != nil || strings.Join(idempotent.Profile.Subjects, ",") != "A,B,D,C" || idempotent.Profile.Revision != 3 ||
		idempotent.Changed != "A" || idempotent.MovedConversations != 0 {
		t.Fatalf("idempotent reorder = %#v err=%v", idempotent, err)
	}
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "A", Target: "A"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("self reorder error = %v, want ErrInvalidInput", err)
	}
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "A", Target: "Z"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown reorder target error = %v, want ErrNotFound", err)
	}
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "Z", Target: "A"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown reorder subject error = %v, want ErrNotFound", err)
	}
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionReorder, Name: "A", Target: "DEFAULT WORKSPACE"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("reorder default workspace target error = %v, want ErrInvalidInput", err)
	}

	renameSame, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "A", NewName: "A"})
	if err != nil || renameSame.Profile.Revision != 3 || renameSame.MovedConversations != 0 ||
		strings.Join(renameSame.Profile.Subjects, ",") != "A,B,D,C" || renameSame.Changed != "A" {
		t.Fatalf("idempotent rename = %#v err=%v", renameSame, err)
	}

	conversation, err := moveStore.CreateConversation(7, "移动测试", "A")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: "B"})
	if err != nil || moved.Workspace != "B" || moved.Changed != "" || moved.MovedConversations != 1 || moved.Profile.Revision != 3 ||
		moved.Conversations[0].Workspace != "B" || moved.Conversations[0].Version != 2 {
		t.Fatalf("move to subject = %#v err=%v", moved, err)
	}
	movedAgain, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: "B"})
	if err != nil || movedAgain.MovedConversations != 0 || movedAgain.Workspace != "B" ||
		movedAgain.Conversations[0].Version != 2 || movedAgain.Profile.Revision != 3 {
		t.Fatalf("idempotent move = %#v err=%v", movedAgain, err)
	}
	toDefault, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID})
	if err != nil || toDefault.Workspace != GlobalWorkspace || toDefault.MovedConversations != 1 ||
		toDefault.Conversations[0].Workspace != GlobalWorkspace || toDefault.Conversations[0].Version != 3 {
		t.Fatalf("move default alias = %#v err=%v", toDefault, err)
	}

	running, err := moveStore.CreateConversation(7, "运行中", "A")
	if err != nil {
		t.Fatal(err)
	}
	accepted := mustBeginTurn(t, moveStore, 7, running.ID, "req-running", 1, "运行")
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: running.ID, Target: "B"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("running move error = %v, want ErrBusy", err)
	}
	stillRunning, err := moveStore.GetConversation(7, running.ID)
	if err != nil || stillRunning.State != ConversationStateRunning || stillRunning.Workspace != "A" ||
		stillRunning.Generation != accepted.Generation || stillRunning.Version != 2 {
		t.Fatalf("running move mutated conversation: %#v err=%v", stillRunning, err)
	}

	archived, err := moveStore.CreateConversation(7, "归档", "A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := moveStore.ArchiveConversation(7, archived.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := moveStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: archived.ID, Target: "B"}); !errors.Is(err, ErrArchived) {
		t.Fatalf("archived move error = %v, want ErrArchived", err)
	}
}

func TestSubjectManageSQLFailureAtomicityAndFailClosedTransaction(t *testing.T) {
	boom := errors.New("subject sql failure")
	cases := []struct {
		name     string
		setup    func(*testing.T, *Store)
		request  SubjectManageRequest
		fault    string
		checkSQL func(*testing.T, Profile, []Conversation)
	}{
		{
			name:    "create update failure",
			request: SubjectManageRequest{Action: SubjectActionCreate, Name: "化学"},
			fault:   "SET subjects = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "rename conversation batch failure",
			request: SubjectManageRequest{Action: SubjectActionRename, Name: "数学", NewName: "高等数学"},
			fault:   "SET workspace = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "rename profile failure rolls conversations back",
			request: SubjectManageRequest{Action: SubjectActionRename, Name: "数学", NewName: "高等数学"},
			fault:   "SET subjects = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "delete conversation batch failure",
			request: SubjectManageRequest{Action: SubjectActionDelete, Name: "数学"},
			fault:   "SET workspace = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "delete profile failure rolls conversations back",
			request: SubjectManageRequest{Action: SubjectActionDelete, Name: "数学"},
			fault:   "SET subjects = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "reorder profile failure",
			request: SubjectManageRequest{Action: SubjectActionReorder, Name: "英语", Target: "数学"},
			fault:   "SET subjects = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
		{
			name:    "move conversation failure",
			request: SubjectManageRequest{Action: SubjectActionMove, ConversationID: "conv_0123456789abcdef0123456789abcdef", Target: "英语"},
			fault:   "SET workspace = ?",
			checkSQL: func(t *testing.T, profile Profile, conversations []Conversation) {
				assertSubjectUnchanged(t, profile, conversations)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := newFakeConn()
			store := mustStore(t, conn)
			fixture := conn.txBackend
			profile, err := store.SaveProfile(7, Profile{
				Major: "软件工程", Grade: "本科", Subjects: []string{"数学", "英语"},
				Goal: "目标", Preferences: map[string]any{"language": "zh"},
			})
			if err != nil || profile.Revision != 1 {
				t.Fatalf("setup profile = %#v err=%v", profile, err)
			}
			conversation, err := store.CreateConversation(7, "事务会话", "数学")
			if err != nil {
				t.Fatal(err)
			}
			if tc.request.Action == SubjectActionMove {
				tc.request.ConversationID = conversation.ID
			}
			beforeRollbacks := fixture.rollbacks
			conn.addFault(tc.fault, boom)
			if _, err := store.ManageSubjects(7, tc.request); err == nil || !errors.Is(err, boom) {
				t.Fatalf("ManageSubjects error = %v, want wrapped boom", err)
			}
			if fixture.rollbacks <= beforeRollbacks {
				t.Fatal("failed subject mutation did not roll back the SQL transaction")
			}
			profileAfter, err := store.GetProfile(7)
			if err != nil {
				t.Fatal(err)
			}
			conversationAfter, err := store.GetConversation(7, conversation.ID)
			if err != nil {
				t.Fatal(err)
			}
			tc.checkSQL(t, profileAfter, []Conversation{conversationAfter})

			var sqliteRevision int64
			var sqliteSubjectsRaw string
			if err := fixture.db.QueryRow(`SELECT subjects, revision FROM ptmj_assistant_profile WHERE user_id = ?`, 7).Scan(&sqliteSubjectsRaw, &sqliteRevision); err != nil {
				t.Fatal(err)
			}
			var sqliteWorkspace string
			var sqliteVersion int64
			if err := fixture.db.QueryRow(`SELECT workspace, version FROM ptmj_assistant_conversation WHERE id = ?`, conversation.ID).Scan(&sqliteWorkspace, &sqliteVersion); err != nil {
				t.Fatal(err)
			}
			if sqliteRevision != 1 || !strings.Contains(sqliteSubjectsRaw, "数学") || !strings.Contains(sqliteSubjectsRaw, "英语") ||
				strings.Contains(sqliteSubjectsRaw, "高等数学") {
				t.Fatalf("sqlite profile kept partial state: revision=%d subjects=%s", sqliteRevision, sqliteSubjectsRaw)
			}
			if sqliteWorkspace != "数学" || sqliteVersion != 1 {
				t.Fatalf("sqlite conversation kept partial state: workspace=%s version=%d", sqliteWorkspace, sqliteVersion)
			}
		})
	}

	insertConn := newFakeConn()
	insertStore := mustStore(t, insertConn)
	insertFixture := insertConn.txBackend
	insertConn.addFault("INSERT INTO ptmj_assistant_profile", boom)
	if _, err := insertStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "数学"}); err == nil || !errors.Is(err, boom) {
		t.Fatalf("create insert failure error = %v, want wrapped boom", err)
	}
	if insertFixture.rollbacks == 0 {
		t.Fatal("failed profile insert did not roll back")
	}
	emptyProfileAfter, err := insertStore.GetProfile(7)
	if err != nil || emptyProfileAfter.Revision != 0 || len(emptyProfileAfter.Subjects) != 0 {
		t.Fatalf("failed profile insert left profile: %#v err=%v", emptyProfileAfter, err)
	}
	var sqliteProfileRows int
	if err := insertFixture.db.QueryRow(`SELECT COUNT(*) FROM ptmj_assistant_profile WHERE user_id = ?`, 7).Scan(&sqliteProfileRows); err != nil {
		t.Fatal(err)
	}
	if sqliteProfileRows != 0 {
		t.Fatalf("failed profile insert left sqlite rows: %d", sqliteProfileRows)
	}

	noTx := &noTransactionConn{}
	store := mustStore(t, noTx)
	_, err = store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "数学"})
	if err == nil || !strings.Contains(err.Error(), "begin transaction failed") {
		t.Fatalf("unavailable transaction error = %v", err)
	}
	if noTx.queryCalled {
		t.Fatal("subject manage must fail closed before querying without a real transaction")
	}
}

func assertSubjectUnchanged(t *testing.T, profile Profile, conversations []Conversation) {
	t.Helper()
	if profile.Revision != 1 || len(profile.Subjects) != 2 || profile.Subjects[0] != "数学" || profile.Subjects[1] != "英语" ||
		profile.Major != "软件工程" || profile.Preferences["language"] != "zh" {
		t.Fatalf("failed mutation changed profile: %#v", profile)
	}
	if len(conversations) != 1 || conversations[0].Workspace != "数学" || conversations[0].Version != 1 {
		t.Fatalf("failed mutation changed conversation: %#v", conversations)
	}
}

func TestSubjectManageConcurrentWritersAndRevisionGuard(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	if _, err := store.SaveProfile(7, Profile{Subjects: []string{"基础"}}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, name := range []string{"数学", "英语"} {
		wg.Add(1)
		go func(subject string) {
			defer wg.Done()
			<-start
			_, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: subject})
			errs <- err
		}(name)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent create error: %v", err)
		}
	}
	final, err := store.GetProfile(7)
	if err != nil || final.Revision != 3 || len(final.Subjects) != 3 ||
		!containsSubject(final.Subjects, "基础") || !containsSubject(final.Subjects, "数学") || !containsSubject(final.Subjects, "英语") {
		t.Fatalf("concurrent creates lost updates: %#v err=%v", final, err)
	}

	staleConn := newFakeConn()
	staleStore := mustStore(t, staleConn)
	if _, err := staleStore.SaveProfile(7, Profile{Subjects: []string{"基础"}}); err != nil {
		t.Fatal(err)
	}
	staleConn.profileRevisionBumpOnLock = true
	if _, err := staleStore.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionCreate, Name: "数学"}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale revision error = %v, want ErrStale", err)
	}
	afterStale, err := staleStore.GetProfile(7)
	if err != nil || afterStale.Revision != 1 || len(afterStale.Subjects) != 1 || afterStale.Subjects[0] != "基础" {
		t.Fatalf("stale revision left partial profile: %#v err=%v", afterStale, err)
	}
}

func TestSubjectManageSQLUsesOwnerLocksRevisionAndNoDSHFields(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	if _, err := store.SaveProfile(7, Profile{Subjects: []string{"数学", "英语"}}); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.CreateConversation(7, "SQL 形状", "数学")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionRename, Name: "数学", NewName: "高等数学"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionMove, ConversationID: conversation.ID, Target: "英语"}); err != nil {
		t.Fatal(err)
	}
	executed, argsHistory := conn.snapshot()
	if len(executed) != len(argsHistory) {
		t.Fatalf("executed/args mismatch: %d vs %d", len(executed), len(argsHistory))
	}
	foundLock, foundRevisionGuard, foundBatch, foundMove, foundListOwner := false, false, false, false, false
	for index, entry := range executed {
		prefix := "E:"
		if strings.HasPrefix(entry, "Q:") {
			prefix = "Q:"
		} else if strings.HasPrefix(entry, "QT:") {
			prefix = "QT:"
		} else if strings.HasPrefix(entry, "ET:") {
			prefix = "ET:"
		}
		query := strings.TrimPrefix(entry, prefix)
		if strings.Count(query, "?") != len(argsHistory[index]) {
			t.Errorf("placeholder mismatch for %q: %d placeholders vs %d args", query, strings.Count(query, "?"), len(argsHistory[index]))
		}
		switch {
		case strings.Contains(query, "FROM ptmj_assistant_profile WHERE user_id = ? FOR UPDATE"):
			foundLock = true
		case strings.Contains(query, "UPDATE ptmj_assistant_profile") && strings.Contains(query, "WHERE user_id = ? AND revision = ?"):
			foundRevisionGuard = true
		case strings.Contains(query, "UPDATE ptmj_assistant_conversation") && strings.Contains(query, "AND workspace = ? AND state <> 'archived'"):
			foundBatch = true
		case strings.Contains(query, "UPDATE ptmj_assistant_conversation") && strings.Contains(query, "state = 'idle' AND workspace = ?"):
			foundMove = true
		case strings.Contains(query, "FROM ptmj_assistant_conversation") && strings.Contains(query, "WHERE user_id = ? AND state <> 'archived'"):
			if strings.Contains(query, "dsh_session_id") {
				t.Errorf("public subject response query selected DSH binding: %s", query)
			}
			foundListOwner = true
		}
	}
	if !foundLock || !foundRevisionGuard || !foundBatch || !foundMove || !foundListOwner {
		t.Fatalf("missing SQL guards: lock=%v revision=%v batch=%v move=%v list=%v", foundLock, foundRevisionGuard, foundBatch, foundMove, foundListOwner)
	}

	result, err := store.ManageSubjects(7, SubjectManageRequest{Action: SubjectActionList})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	payload := string(encoded)
	lower := strings.ToLower(payload)
	for _, forbidden := range []string{"dsh_session", "dshsession", "api_key", "apikey", "token", "path"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("subject response leaks %q: %s", forbidden, payload)
		}
	}
	for _, required := range []string{`"profile"`, `"workspace"`, `"conversations"`, `"changed"`, `"movedConversations"`} {
		if !strings.Contains(payload, required) {
			t.Fatalf("subject response missing %s: %s", required, payload)
		}
	}
}
