// The registered provider with a real agent and server, on a project that is a
// working copy (08 M1, M9, M10 without the windows). Runs only when
// AVCS_TEST_LIVE=1: it creates an asset in the project and commits it twice.

#include "AVCSAgentClient.h"
#include "Engine/Blueprint.h"
#include "Engine/BlueprintGeneratedClass.h"
#include "Features/IModularFeatures.h"
#include "GameFramework/Actor.h"
#include "HAL/FileManager.h"
#include "HAL/PlatformMisc.h"
#include "ISourceControlProvider.h"
#include "ISourceControlRevision.h"
#include "ISourceControlState.h"
#include "Kismet2/BlueprintEditorUtils.h"
#include "Kismet2/KismetEditorUtilities.h"
#include "Misc/AutomationTest.h"
#include "Misc/PackageName.h"
#include "Misc/Paths.h"
#include "SourceControlOperations.h"
#include "UObject/Package.h"
#include "UObject/SavePackage.h"

#if WITH_DEV_AUTOMATION_TESTS

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSLiveTest, "AVCS.Live.HistoryAndDiff",
	EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

bool FAVCSLiveTest::RunTest(const FString& Parameters)
{
	if (FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_TEST_LIVE")) != TEXT("1"))
	{
		AddInfo(TEXT("skipped: AVCS_TEST_LIVE is not set"));
		return true;
	}
	ISourceControlProvider* Provider = nullptr;
	for (ISourceControlProvider* Candidate : IModularFeatures::Get().GetModularFeatureImplementations<ISourceControlProvider>(TEXT("SourceControl")))
	{
		if (Candidate->GetName() == TEXT("AVCS"))
		{
			Provider = Candidate;
		}
	}
	if (!TestNotNull(TEXT("the provider"), Provider))
	{
		return false;
	}
	const ECommandResult::Type Connected = Provider->Execute(ISourceControlOperation::Create<FConnect>(), EConcurrency::Synchronous);
	AddInfo(Provider->GetStatusText().ToString().Replace(TEXT("\n"), TEXT(" | ")));
	if (!TestEqual(TEXT("Connect"), Connected, ECommandResult::Succeeded))
	{
		return false;
	}

	const FString PackageName = TEXT("/Game/AVCSLive/BP_Live");
	const FString File = FPaths::ConvertRelativePathToFull(
		FPackageName::LongPackageNameToFilename(PackageName, FPackageName::GetAssetPackageExtension()));
	const FString WorkspaceId = [this]()
	{
		const TSharedRef<FJsonObject> Find = MakeShared<FJsonObject>();
		Find->SetStringField(TEXT("path"), FPaths::ConvertRelativePathToFull(FPaths::ProjectDir()));
		TSharedPtr<FJsonObject> Result;
		FAVCSError Error;
		TestTrue(TEXT("workspace.find"), FAVCSAgentClient().Call(TEXT("workspace.find"), Find, Result, Error));
		return Result.IsValid() ? Result->GetStringField(TEXT("id")) : FString();
	}();
	const auto Call = [this, &WorkspaceId, &File](const TCHAR* Method, const FString& Message)
	{
		const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
		Params->SetStringField(TEXT("workspace_id"), WorkspaceId);
		Params->SetArrayField(TEXT("paths"), {MakeShared<FJsonValueString>(File)});
		if (!Message.IsEmpty())
		{
			Params->SetStringField(TEXT("message"), Message);
			Params->SetStringField(TEXT("op_id"), FGuid::NewGuid().ToString(EGuidFormats::DigitsWithHyphensLower));
		}
		TSharedPtr<FJsonObject> Result;
		FAVCSError Error;
		if (!FAVCSAgentClient().Call(Method, Params, Result, Error))
		{
			AddError(FString(Method) + TEXT(": ") + Error.Code + TEXT(" ") + Error.Message);
		}
	};
	const auto State = [Provider, &File](bool bHistory)
	{
		const TSharedRef<FUpdateStatus> Update = ISourceControlOperation::Create<FUpdateStatus>();
		Update->SetUpdateHistory(bHistory);
		Provider->Execute(Update, TArray<FString>{File}, EConcurrency::Synchronous);
		TArray<FSourceControlStateRef> States;
		Provider->GetState(TArray<FString>{File}, States, EStateCacheUsage::Use);
		return States[0];
	};

	UPackage* Package = CreatePackage(*PackageName);
	UBlueprint* Blueprint = FKismetEditorUtilities::CreateBlueprint(AActor::StaticClass(), Package, TEXT("BP_Live"),
		BPTYPE_Normal, UBlueprint::StaticClass(), UBlueprintGeneratedClass::StaticClass());
	FSavePackageArgs SaveArgs;
	SaveArgs.TopLevelFlags = RF_Public | RF_Standalone;
	const auto Save = [this, Package, Blueprint, &File, &SaveArgs]()
	{
		return TestTrue(TEXT("saved"), UPackage::SavePackage(Package, Blueprint, *File, SaveArgs));
	};
	if (!Save())
	{
		return false;
	}
	TestTrue(TEXT("a new asset"), State(false)->IsAdded());

	Call(TEXT("commit.create"), TEXT("первая версия"));
	const FSourceControlStateRef Committed = State(false);
	TestTrue(TEXT("committed: can check out"), Committed->CanCheckout() && !Committed->IsModified());
	TestTrue(TEXT("committed: read-only"), IFileManager::Get().IsReadOnly(*File));

	Call(TEXT("locks.acquire"), FString());
	TestTrue(TEXT("locked by me"), State(false)->IsCheckedOut());
	FEdGraphPinType Type;
	Type.PinCategory = TEXT("int");
	FBlueprintEditorUtils::AddMemberVariable(Blueprint, TEXT("Speed"), Type);
	if (!Save())
	{
		return false;
	}
	// The agent learns of the change from its watcher, a moment after the save.
	const double Deadline = FPlatformTime::Seconds() + 10.0;
	while (!State(false)->IsModified() && FPlatformTime::Seconds() < Deadline)
	{
		FPlatformProcess::Sleep(0.2f);
	}
	TestTrue(TEXT("modified"), State(false)->IsModified());
	Call(TEXT("commit.create"), TEXT("добавлена переменная"));

	const FSourceControlStateRef WithHistory = State(true);
	if (!TestEqual(TEXT("two revisions"), WithHistory->GetHistorySize(), 2))
	{
		return false;
	}
	for (int32 Index = 0; Index < 2; ++Index)
	{
		const TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> Revision = WithHistory->GetHistoryItem(Index);
		AddInfo(FString::Printf(TEXT("%s %s %s %s: %s"), *Revision->GetRevision(), *Revision->GetAction(),
			*Revision->GetUserName(), *Revision->GetDate().ToIso8601(), *Revision->GetDescription()));
	}
	TestEqual(TEXT("newest first"), WithHistory->GetHistoryItem(0)->GetDescription(), FString(TEXT("добавлена переменная")));
	TestTrue(TEXT("the current revision"), WithHistory->GetCurrentRevision() == WithHistory->GetHistoryItem(0));

	// Diff Against Depot: the editor loads the file that Get gives.
	FString Downloaded;
	if (!TestTrue(TEXT("the first version is downloaded"), WithHistory->GetHistoryItem(1)->Get(Downloaded)))
	{
		return false;
	}
	AddInfo(Downloaded);
	UPackage* Old = LoadPackage(nullptr, *Downloaded, LOAD_ForDiff | LOAD_DisableCompileOnLoad);
	if (!TestNotNull(TEXT("and loads as a package"), Old))
	{
		return false;
	}
	const UBlueprint* OldBlueprint = FindObject<UBlueprint>(Old, TEXT("BP_Live"));
	if (TestNotNull(TEXT("with the blueprint"), OldBlueprint))
	{
		TestEqual(TEXT("without the variable"), OldBlueprint->NewVariables.Num(), 0);
		TestEqual(TEXT("the new one has it"), Blueprint->NewVariables.Num(), 1);
	}
	return true;
}

#endif
