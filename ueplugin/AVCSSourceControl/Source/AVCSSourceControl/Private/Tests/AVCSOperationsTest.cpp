// The workers of the operations (06 §5) against an agent made of answers: what
// they send and what they make of the errors.

#include "AVCSSourceControlProvider.h"
#include "AVCSWorkers.h"
#include "HAL/FileManager.h"
#include "Misc/AutomationTest.h"
#include "Misc/FileHelper.h"
#include "Misc/Paths.h"
#include "Serialization/JsonReader.h"
#include "Serialization/JsonSerializer.h"
#include "SourceControlOperations.h"

#if WITH_DEV_AUTOMATION_TESTS

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSOperationsTest, "AVCS.Workers.Operations",
	EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

bool FAVCSOperationsTest::RunTest(const FString& Parameters)
{
	AddExpectedError(TEXT("SourceControl"), EAutomationExpectedErrorFlags::Contains, 0);

	const FString Root = FPaths::ConvertRelativePathToFull(FPaths::ProjectSavedDir() / TEXT("AVCSOps"));
	const FString File = Root / TEXT("a.uasset");
	const FString Locked = Root / TEXT("b.uasset");

	struct FAgent
	{
		FCriticalSection Lock;
		TMap<FString, TSharedPtr<FJsonObject>> Sent;
		TMap<FString, FString> Answers;
		TMap<FString, FString> Errors;
	};
	const TSharedRef<FAgent, ESPMode::ThreadSafe> Agent = MakeShared<FAgent, ESPMode::ThreadSafe>();
	const auto Parse = [](const FString& Json)
	{
		TSharedPtr<FJsonObject> Object;
		FJsonSerializer::Deserialize(TJsonReaderFactory<>::Create(Json), Object);
		return Object;
	};

	FAVCSSourceControlProvider Provider;
	AVCSRegisterWorkers(Provider);
	Provider.SetAgentCall([Agent, Parse](const FString& Method, const TSharedRef<FJsonObject>& Params,
		TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError, TFunction<void(const TSharedPtr<FJsonObject>&)>)
	{
		const FScopeLock Guard(&Agent->Lock);
		Agent->Sent.Add(Method, Params);
		if (const FString* Error = Agent->Errors.Find(Method))
		{
			const TSharedPtr<FJsonObject> Json = Parse(*Error);
			OutError.Code = Json->GetStringField(TEXT("code"));
			OutError.Message = Json->GetStringField(TEXT("message"));
			const TSharedPtr<FJsonObject>* Details = nullptr;
			if (Json->TryGetObjectField(TEXT("details"), Details))
			{
				OutError.Details = *Details;
			}
			return false;
		}
		const FString* Answer = Agent->Answers.Find(Method);
		OutResult = Parse(Answer != nullptr ? *Answer : FString(TEXT("{}")));
		return true;
	});
	FAVCSWorkspaceInfo Info;
	Info.Id = TEXT("w1");
	Info.RootPath = Root;
	Provider.SetConnection(true, Info, TEXT("1"), FText());

	const auto Run = [&Provider](const FSourceControlOperationRef& Operation, const TArray<FString>& Files)
	{
		return Provider.ISourceControlProvider::Execute(Operation, Files);
	};
	const auto Errors = [](const FSourceControlOperationRef& Operation)
	{
		FString All;
		for (const FText& Error : Operation->GetResultInfo().ErrorMessages)
		{
			All += Error.ToString() + TEXT("\n");
		}
		return All;
	};

	for (const TCHAR* Name : {TEXT("CheckOut"), TEXT("CheckIn"), TEXT("MarkForAdd"), TEXT("Delete"), TEXT("Revert"),
		TEXT("Sync"), TEXT("Copy"), TEXT("Resolve"), TEXT("UpdateStatus"), TEXT("Connect")})
	{
		TestTrue(FString(TEXT("worker ")) + Name, Provider.CanExecuteOperation(Name == FString(TEXT("Sync"))
			? static_cast<FSourceControlOperationRef>(ISourceControlOperation::Create<FSync>())
			: Name == FString(TEXT("CheckOut")) ? static_cast<FSourceControlOperationRef>(ISourceControlOperation::Create<FCheckOut>())
			: static_cast<FSourceControlOperationRef>(ISourceControlOperation::Create<FUpdateStatus>())));
	}

	// M5: the owner of the lock is named.
	Agent->Errors.Add(TEXT("locks.acquire"), TEXT("{\"code\":\"LOCKED_BY_OTHER\",\"message\":\"m\",\"details\":{\"locks\":[{\"path\":\"a.uasset\",\"owner\":{\"login\":\"petr\",\"display_name\":\"Пётр\"},\"host_name\":\"PC-2\"}]}}"));
	const TSharedRef<FCheckOut> CheckOut = ISourceControlOperation::Create<FCheckOut>();
	TestEqual(TEXT("check out refused"), Run(CheckOut, {File}), ECommandResult::Failed);
	TestTrue(TEXT("by whom"), Errors(CheckOut).Contains(TEXT("Файл заблокирован: Пётр (PC-2)")));

	Agent->Answers.Add(TEXT("commit.create"), TEXT("{\"commit\":{\"id\":7},\"released_locks\":[]}"));
	const TSharedRef<FCheckIn> CheckIn = ISourceControlOperation::Create<FCheckIn>();
	CheckIn->SetDescription(FText::FromString(TEXT("описание")));
	CheckIn->SetKeepCheckedOut(true);
	TestEqual(TEXT("check in"), Run(CheckIn, {File, TEXT("C:/Elsewhere/x.uasset")}), ECommandResult::Succeeded);
	TestEqual(TEXT("the number of the commit"), CheckIn->GetSuccessMessage().ToString(), FString(TEXT("Коммит #7 отправлен")));
	TestTrue(TEXT("sent"), Agent->Sent[TEXT("commit.create")]->GetStringField(TEXT("message")) == TEXT("описание")
		&& Agent->Sent[TEXT("commit.create")]->GetArrayField(TEXT("paths")).Num() == 1
		&& Agent->Sent[TEXT("commit.create")]->GetArrayField(TEXT("keep_locks")).Num() == 1
		&& !Agent->Sent[TEXT("commit.create")]->GetStringField(TEXT("op_id")).IsEmpty());

	// A file locked by another user is not deleted.
	FFileHelper::SaveStringToFile(TEXT("x"), *File);
	FFileHelper::SaveStringToFile(TEXT("x"), *Locked);
	Provider.GetStateInternal(Locked)->Status.bLocked = true;
	Provider.GetStateInternal(Locked)->Status.LockOwner = TEXT("Пётр");
	const TSharedRef<FDelete> Delete = ISourceControlOperation::Create<FDelete>();
	TestEqual(TEXT("delete"), Run(Delete, {File, Locked}), ECommandResult::Failed);
	TestTrue(TEXT("the free file is gone, the locked one stays"),
		!IFileManager::Get().FileExists(*File) && IFileManager::Get().FileExists(*Locked));
	TestEqual(TEXT("the agent looks at the deleted one"), Agent->Sent[TEXT("workspace.refresh")]->GetArrayField(TEXT("paths")).Num(), 1);

	Provider.GetStateInternal(File)->Status.Local = TEXT("excluded");
	Run(ISourceControlOperation::Create<FMarkForAdd>(), {File, Locked});
	TestEqual(TEXT("only the excluded file is included"), Agent->Sent[TEXT("changes.include")]->GetArrayField(TEXT("paths")).Num(), 1);

	Run(ISourceControlOperation::Create<FRevert>(), {File});
	TestTrue(TEXT("revert releases the lock and keeps added files"),
		!Agent->Sent[TEXT("changes.revert")]->GetBoolField(TEXT("delete_added"))
		&& Agent->Sent[TEXT("changes.revert")]->GetBoolField(TEXT("release_locks")));
	Agent->Sent.Remove(TEXT("changes.revert"));
	const TSharedRef<FRevert> Soft = ISourceControlOperation::Create<FRevert>();
	Soft->SetSoftRevert(true);
	Run(Soft, {File});
	TestTrue(TEXT("a soft revert does not touch the content"),
		!Agent->Sent.Contains(TEXT("changes.revert")) && Agent->Sent.Contains(TEXT("locks.release")));

	Agent->Answers.Add(TEXT("sync.run"), TEXT("{\"conflicts\":[],\"failed\":[{\"path\":\"Content/A.umap\",\"code\":\"FILE_IN_USE\",\"message\":\"m\"},{\"path\":\"Content/B.uasset\",\"code\":\"FILE_IN_USE\",\"message\":\"m\"}]}"));
	const TSharedRef<FSync> Sync = ISourceControlOperation::Create<FSync>();
	Sync->SetRevision(TEXT("#12"));
	TestEqual(TEXT("sync with busy files"), Run(Sync, {}), ECommandResult::Failed);
	TestTrue(TEXT("one message with both"), Sync->GetResultInfo().ErrorMessages.Num() == 1
		&& Errors(Sync).Contains(TEXT("Content/A.umap")) && Errors(Sync).Contains(TEXT("Content/B.uasset")));
	TestEqual(TEXT("to the revision"), static_cast<int32>(Agent->Sent[TEXT("sync.run")]->GetNumberField(TEXT("to_commit"))), 12);
	TestEqual(TEXT("the whole copy"), Agent->Sent[TEXT("sync.run")]->GetArrayField(TEXT("paths")).Num(), 0);

	Run(ISourceControlOperation::Create<FResolve>(), {File});
	TestEqual(TEXT("resolved as mine"), Agent->Sent[TEXT("conflicts.resolve")]->GetStringField(TEXT("resolution")), FString(TEXT("mine")));

	Agent->Sent.Reset();
	TestEqual(TEXT("copy"), Run(ISourceControlOperation::Create<FCopy>(), {File}), ECommandResult::Succeeded);
	TestEqual(TEXT("asks nothing"), Agent->Sent.Num(), 0);

	Provider.Close();
	IFileManager::Get().DeleteDirectory(*Root, false, true);
	return true;
}

#endif
