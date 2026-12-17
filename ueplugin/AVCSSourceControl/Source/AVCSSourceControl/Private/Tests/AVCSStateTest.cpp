// The states of the files (06 §6, §7.1) and Connect with UpdateStatus against an
// agent made of answers.

#include "AVCSSourceControlProvider.h"
#include "AVCSWorkers.h"
#include "Misc/AutomationTest.h"
#include "Misc/Paths.h"
#include "Serialization/JsonReader.h"
#include "Serialization/JsonSerializer.h"
#include "Textures/SlateIcon.h"
#include "SourceControlOperations.h"

#if WITH_DEV_AUTOMATION_TESTS

namespace
{
	TSharedPtr<FJsonObject> Parse(const FString& Json)
	{
		TSharedPtr<FJsonObject> Object;
		FJsonSerializer::Deserialize(TJsonReaderFactory<>::Create(Json), Object);
		return Object;
	}

	FAVCSSourceControlState State(const TCHAR* Json)
	{
		FAVCSSourceControlState Result(TEXT("C:/P/a.uasset"));
		Result.Status = FAVCSFileStatus::FromJson(*Parse(Json));
		return Result;
	}
}

#define AVCS_TEST_FLAGS (EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSStateTableTest, "AVCS.State.Table", AVCS_TEST_FLAGS)

bool FAVCSStateTableTest::RunTest(const FString& Parameters)
{
	FAVCSSourceControlState Free = State(TEXT("{\"abs_path\":\"C:\\\\P\\\\a.uasset\",\"local\":\"unchanged\",\"remote\":\"current\",\"tracked\":true,\"lockable\":true,\"lock\":null,\"have_commit\":5,\"head_commit\":5,\"conflict\":null}"));
	Free.bEnforceReadonly = true;
	TestEqual(TEXT("forward slashes"), Free.GetFilename(), FString(TEXT("C:/P/a.uasset")));
	TestTrue(TEXT("free: can check out"), Free.CanCheckout() && !Free.IsCheckedOut() && !Free.CanEdit() && Free.CanDelete());
	TestTrue(TEXT("free: current and controlled"), Free.IsCurrent() && Free.IsSourceControlled() && !Free.IsUnknown() && !Free.IsModified());
	TestTrue(TEXT("free: no icon"), Free.GetIcon().GetStyleName().IsNone() && !Free.CanRevert() && !Free.CanCheckIn());

	const FAVCSSourceControlState Mine = State(TEXT("{\"local\":\"modified\",\"remote\":\"current\",\"tracked\":true,\"lockable\":true,\"lock\":{\"is_mine\":true,\"owner_name\":\"Я\",\"host_name\":\"PC\"}}"));
	TestTrue(TEXT("mine: checked out"), Mine.IsCheckedOut() && Mine.CanCheckIn() && Mine.CanRevert() && Mine.CanEdit() && !Mine.CanCheckout());
	TestEqual(TEXT("mine: icon"), Mine.GetIcon().GetStyleName(), FName(TEXT("RevisionControl.CheckedOut")));

	const FAVCSSourceControlState Other = State(TEXT("{\"local\":\"unchanged\",\"remote\":\"outdated\",\"tracked\":true,\"lockable\":true,\"have_commit\":120,\"head_commit\":124,\"lock\":{\"is_mine\":false,\"owner_name\":\"Иван Петров\",\"host_name\":\"PC-07\"}}"));
	FString Who;
	TestTrue(TEXT("other: locked by them"), Other.IsCheckedOutOther(&Who) && !Other.CanCheckout() && !Other.CanDelete() && !Other.IsCurrent());
	TestEqual(TEXT("other: who"), Who, FString(TEXT("Иван Петров (PC-07)")));
	TestEqual(TEXT("other: the lock comes before the version"), Other.GetIcon().GetStyleName(), FName(TEXT("RevisionControl.CheckedOutByOtherUser")));

	const FAVCSSourceControlState Conflict = State(TEXT("{\"local\":\"conflicted\",\"remote\":\"outdated\",\"tracked\":true,\"have_commit\":3,\"conflict\":{\"server_commit\":7}}"));
	const ISourceControlState::FResolveInfo Resolve = Conflict.GetResolveInfo();
	TestTrue(TEXT("conflict"), Conflict.IsConflicted() && Conflict.IsModified() && !Conflict.CanCheckIn());
	TestTrue(TEXT("conflict: revisions"), Resolve.BaseRevision == TEXT("#3") && Resolve.RemoteRevision == TEXT("#7"));

	const FAVCSSourceControlState Excluded = State(TEXT("{\"local\":\"excluded\",\"remote\":\"none\",\"tracked\":false}"));
	const FAVCSSourceControlState Added = State(TEXT("{\"local\":\"added\",\"remote\":\"none\",\"tracked\":false}"));
	TestTrue(TEXT("added: the editor may delete it"), Added.IsAdded() && Added.IsSourceControlled() && Added.CanDelete() && Added.CanCheckIn());
	TestTrue(TEXT("excluded"), Excluded.IsIgnored() && Excluded.CanAdd() && !Excluded.IsSourceControlled() && Excluded.IsLocal());
	TestTrue(TEXT("no status yet"), FAVCSSourceControlState(TEXT("C:/P/b")).IsUnknown());

	const auto Revision = FAVCSSourceControlRevision::FromJson(*Parse(TEXT("{\"commit_id\":12,\"author_name\":\"Иван\",\"message\":\"m\",\"created_at\":\"2026-12-17T02:13:51.123456789Z\",\"action\":\"modify\",\"size\":7,\"moved_from\":null}")),
		TEXT("C:/P/a.uasset"), TEXT("w"), FAVCSCall());
	TestTrue(TEXT("revision"), Revision->GetRevision() == TEXT("#12") && Revision->GetAction() == TEXT("edit")
		&& Revision->GetUserName() == TEXT("Иван") && Revision->GetFileSize() == 7);
	TestTrue(TEXT("date"), Revision->GetDate().GetYear() == 2026 && Revision->GetDate().GetMinute() == 13);
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSConnectStatusTest, "AVCS.Workers.ConnectAndStatus", AVCS_TEST_FLAGS)

bool FAVCSConnectStatusTest::RunTest(const FString& Parameters)
{
	AddExpectedError(TEXT("Папка проекта не подключена"), EAutomationExpectedErrorFlags::Contains, 0);

	FString Project = FPaths::ConvertRelativePathToFull(FPaths::ProjectDir());
	FPaths::NormalizeDirectoryName(Project);
	const FString Asset = Project + TEXT("/Content/A.uasset");

	struct FAgent
	{
		FCriticalSection Lock;
		TArray<FString> Methods;
		TSharedPtr<FJsonObject> Status;
		bool bHasWorkspace = false;
	};
	const TSharedRef<FAgent, ESPMode::ThreadSafe> Agent = MakeShared<FAgent, ESPMode::ThreadSafe>();

	FAVCSSourceControlProvider Provider;
	AVCSRegisterWorkers(Provider);
	// Here the operation after a failed Connect connects at once; the pause between
	// the attempts (06 §3.4) is tested by AVCS.Command.Offline.
	Provider.SetConnectRetryPeriod(0.0);
	Provider.SetAgentCall([Agent, Project, Asset](const FString& Method, const TSharedRef<FJsonObject>& Params,
		TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError, TFunction<void(const TSharedPtr<FJsonObject>&)>)
	{
		const FScopeLock Guard(&Agent->Lock);
		Agent->Methods.Add(Method);
		if (Method == TEXT("agent.hello"))
		{
			OutResult = Parse(TEXT("{\"agent_version\":\"1.0.0\",\"protocol\":1}"));
		}
		else if (Method == TEXT("workspace.find"))
		{
			if (!Agent->bHasWorkspace)
			{
				OutError.Code = TEXT("WORKSPACE_NOT_FOUND");
				return false;
			}
			OutResult = Parse(TEXT("{\"id\":\"w1\",\"repo\":\"villa\",\"branch\":\"main\",\"user_login\":\"ivan\",\"server_url\":\"https://vcs:7443\",\"connection\":\"online\",\"incoming_count\":3,\"change_count\":5,\"enforce_readonly\":true}"));
			OutResult->SetStringField(TEXT("root_path"), Project.Replace(TEXT("/"), TEXT("\\")));
		}
		else if (Method == TEXT("status.get"))
		{
			Agent->Status = Params;
			OutResult = Parse(TEXT("{\"files\":[{\"path\":\"Content/A.uasset\",\"local\":\"unchanged\",\"remote\":\"current\",\"tracked\":true,\"lockable\":true,\"have_commit\":2}],\"history\":{\"Content/A.uasset\":[{\"commit_id\":2,\"action\":\"add\"}]}}"));
			OutResult->GetArrayField(TEXT("files"))[0]->AsObject()->SetStringField(TEXT("abs_path"), Asset.Replace(TEXT("/"), TEXT("\\")));
		}
		return true;
	});

	const TSharedRef<FConnect> Connect = ISourceControlOperation::Create<FConnect>();
	TestEqual(TEXT("outside of a working copy"), Provider.ISourceControlProvider::Execute(Connect), ECommandResult::Failed);
	TestTrue(TEXT("a clear error"), Connect->GetErrorText().ToString().Contains(TEXT("не подключена")));
	TestTrue(TEXT("shown in the settings"), Provider.GetStatusText().ToString().Contains(TEXT("не подключена")));

	Agent->bHasWorkspace = true;
	TArray<FSourceControlStateRef> States;
	Provider.GetState(TArray<FString>{Asset, TEXT("C:/Elsewhere/engine.uasset")}, States, EStateCacheUsage::ForceUpdate);
	TestTrue(TEXT("connected on the way"), Provider.IsAvailable() && Provider.UsesLocalReadOnlyState());
	TestTrue(TEXT("counters"), Provider.IsAtLatestRevision() == TOptional<bool>(false) && Provider.GetNumLocalChanges() == TOptional<int>(5));
	const FString Text = Provider.GetStatusText().ToString();
	TestTrue(TEXT("the status names the copy, the branch and the user"),
		Text.Contains(Project) && Text.Contains(TEXT("main")) && Text.Contains(TEXT("ivan")));
	if (TestTrue(TEXT("the agent is asked"), Agent->Status.IsValid()))
	{
		TestEqual(TEXT("only the files of the copy are asked"), Agent->Status->GetArrayField(TEXT("paths")).Num(), 1);
	}
	if (TestEqual(TEXT("states"), States.Num(), 2))
	{
		TestTrue(TEXT("the asset has its state"), States[0]->CanCheckout());
		TestTrue(TEXT("the other file is unknown"), States[1]->IsUnknown());
		TestEqual(TEXT("no history without asking"), States[0]->GetHistorySize(), 0);
	}

	const TSharedRef<FUpdateStatus> Update = ISourceControlOperation::Create<FUpdateStatus>();
	Update->SetUpdateHistory(true);
	Provider.ISourceControlProvider::Execute(Update, TArray<FString>{Asset});
	TestTrue(TEXT("history"), States[0]->GetHistorySize() == 1 && States[0]->GetCurrentRevision().IsValid());
	TestEqual(TEXT("cached"), Provider.GetCachedStateByPredicate([](const FSourceControlStateRef& S) { return !S->IsUnknown(); }).Num(), 1);
	Provider.Close();
	return true;
}

#endif
