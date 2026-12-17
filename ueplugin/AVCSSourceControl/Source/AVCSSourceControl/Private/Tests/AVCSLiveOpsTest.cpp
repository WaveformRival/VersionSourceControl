// The operations of the editor with a real server and two users (08 M4-M7,
// M11-M13, M15, M17 without the windows). The editor is the first user and must
// run with -SCCProvider=AVCS; the second one is an agent on the pipe of
// AVCS_TEST_PIPE2 with a working copy in AVCS_TEST_ROOT2. Skipped without them.

#include "AVCSAgentClient.h"
#include "AssetRegistry/AssetRegistryModule.h"
#include "AssetToolsModule.h"
#include "Dom/JsonValue.h"
#include "Engine/Blueprint.h"
#include "Engine/BlueprintGeneratedClass.h"
#include "GameFramework/Actor.h"
#include "HAL/FileManager.h"
#include "HAL/PlatformMisc.h"
#include "IAssetTools.h"
#include "ISourceControlModule.h"
#include "ISourceControlProvider.h"
#include "ISourceControlState.h"
#include "Kismet2/BlueprintEditorUtils.h"
#include "Kismet2/KismetEditorUtilities.h"
#include "Misc/AutomationTest.h"
#include "Misc/FileHelper.h"
#include "Misc/PackageName.h"
#include "Misc/Paths.h"
#include "ObjectTools.h"
#include "SourceControlHelpers.h"
#include "SourceControlOperations.h"
#include "UObject/Package.h"
#include "UObject/SavePackage.h"

#if WITH_DEV_AUTOMATION_TESTS

namespace
{
	struct FLive
	{
		FAutomationTestBase& Test;
		FAVCSAgentEnvironment Second;
		FString Root2;

		explicit FLive(FAutomationTestBase& InTest)
			: Test(InTest)
		{
		}

		static ISourceControlProvider& Provider()
		{
			return ISourceControlModule::Get().GetProvider();
		}

		static FString FileOf(const FString& PackageName)
		{
			return FPaths::ConvertRelativePathToFull(
				FPackageName::LongPackageNameToFilename(PackageName, FPackageName::GetAssetPackageExtension()));
		}

		bool Run(const FSourceControlOperationRef& Operation, const TArray<FString>& Files, FString* OutErrors = nullptr)
		{
			const bool bOk = Provider().Execute(Operation, Files, EConcurrency::Synchronous) == ECommandResult::Succeeded;
			for (const FText& Error : Operation->GetResultInfo().ErrorMessages)
			{
				if (OutErrors != nullptr)
				{
					*OutErrors += Error.ToString();
				}
				else
				{
					Test.AddInfo(Error.ToString());
				}
			}
			return bOk;
		}

		static FSourceControlStateRef State(const FString& File)
		{
			Provider().Execute(ISourceControlOperation::Create<FUpdateStatus>(), TArray<FString>{File}, EConcurrency::Synchronous);
			TArray<FSourceControlStateRef> States;
			Provider().GetState(TArray<FString>{File}, States, EStateCacheUsage::Use);
			return States[0];
		}

		/** The agent learns of changes from its watcher and from the server, a moment later. */
		static bool Eventually(TFunctionRef<bool()> Done)
		{
			const double Deadline = FPlatformTime::Seconds() + 30.0;
			while (!Done())
			{
				if (FPlatformTime::Seconds() > Deadline)
				{
					return false;
				}
				FPlatformProcess::Sleep(0.3f);
			}
			return true;
		}

		/** A call of an agent about the working copy of Folder; Paths may be empty. */
		TSharedPtr<FJsonObject> Call(const FAVCSAgentEnvironment& Agent, const FString& Folder, const TCHAR* Method,
			const TArray<FString>& Paths, bool bMustSucceed = true)
		{
			const FAVCSAgentClient Client(Agent);
			const TSharedRef<FJsonObject> Find = MakeShared<FJsonObject>();
			Find->SetStringField(TEXT("path"), Folder);
			TSharedPtr<FJsonObject> Result;
			FAVCSError Error;
			if (!Client.Call(TEXT("workspace.find"), Find, Result, Error))
			{
				Test.AddError(TEXT("workspace.find: ") + Error.Message);
				return MakeShared<FJsonObject>();
			}
			const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
			Params->SetStringField(TEXT("workspace_id"), Result->GetStringField(TEXT("id")));
			TArray<TSharedPtr<FJsonValue>> Values;
			for (const FString& Path : Paths)
			{
				Values.Add(MakeShared<FJsonValueString>(Path));
			}
			Params->SetArrayField(TEXT("paths"), Values);
			Params->SetStringField(TEXT("op_id"), FGuid::NewGuid().ToString(EGuidFormats::DigitsWithHyphensLower));
			if (!Client.Call(Method, Params, Result, Error) && bMustSucceed)
			{
				Test.AddError(FString(Method) + TEXT(": ") + Error.Code + TEXT(" ") + Error.Message);
			}
			return Result.IsValid() ? Result : MakeShared<FJsonObject>().ToSharedPtr();
		}

		/** The status of one file of the second user. */
		TSharedPtr<FJsonObject> SecondStatus(const FString& Relative)
		{
			const TSharedPtr<FJsonObject> Result = Call(Second, Root2, TEXT("status.get"), {Root2 / Relative});
			const TArray<TSharedPtr<FJsonValue>>* Files = nullptr;
			return Result->TryGetArrayField(TEXT("files"), Files) && Files->Num() == 1
				? (*Files)[0]->AsObject() : MakeShared<FJsonObject>().ToSharedPtr();
		}

		UBlueprint* NewBlueprint(const FString& PackageName)
		{
			UPackage* Package = CreatePackage(*PackageName);
			UBlueprint* Blueprint = FKismetEditorUtilities::CreateBlueprint(AActor::StaticClass(), Package,
				*FPackageName::GetShortName(PackageName), BPTYPE_Normal, UBlueprint::StaticClass(), UBlueprintGeneratedClass::StaticClass());
			FAssetRegistryModule::AssetCreated(Blueprint);
			Save(Blueprint);
			return Blueprint;
		}

		void Save(UBlueprint* Blueprint)
		{
			UPackage* Package = Blueprint->GetOutermost();
			FSavePackageArgs Args;
			Args.TopLevelFlags = RF_Public | RF_Standalone;
			Test.TestTrue(TEXT("saved"), UPackage::SavePackage(Package, Blueprint, *FileOf(Package->GetName()), Args));
		}

		static void AddVariable(UBlueprint* Blueprint, const TCHAR* Name)
		{
			FEdGraphPinType Type;
			Type.PinCategory = TEXT("int");
			FBlueprintEditorUtils::AddMemberVariable(Blueprint, Name, Type);
		}

		bool Submit(const TArray<FString>& Files, const TCHAR* Message)
		{
			const TSharedRef<FCheckIn> CheckIn = ISourceControlOperation::Create<FCheckIn>();
			CheckIn->SetDescription(FText::FromString(Message));
			const bool bOk = Run(CheckIn, Files);
			Test.AddInfo(FString::Printf(TEXT("%s: %s"), Message, *CheckIn->GetSuccessMessage().ToString()));
			return bOk;
		}
	};

	TArray<uint8> Bytes(const FString& File)
	{
		TArray<uint8> Data;
		FFileHelper::LoadFileToArray(Data, *File);
		return Data;
	}
}

#define AVCS_TEST_FLAGS (EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSLiveOperationsTest, "AVCS.LiveOps.TwoUsers", AVCS_TEST_FLAGS)

bool FAVCSLiveOperationsTest::RunTest(const FString& Parameters)
{
	// M5 refuses a check out, and the provider logs the refusal.
	AddExpectedError(TEXT("Файл заблокирован"), EAutomationExpectedErrorFlags::Contains, 1);
	// M16 cancels a sync, which is logged the same way.
	AddExpectedError(TEXT("Операция отменена"), EAutomationExpectedErrorFlags::Contains, 1);
	FLive Live(*this);
	Live.Second.PipeName = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_TEST_PIPE2"));
	Live.Second.bNoAutostart = true;
	Live.Root2 = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_TEST_ROOT2"));
	if (Live.Second.PipeName.IsEmpty() || Live.Root2.IsEmpty())
	{
		AddInfo(TEXT("skipped: AVCS_TEST_PIPE2 and AVCS_TEST_ROOT2 are not set"));
		return true;
	}
	FPaths::NormalizeDirectoryName(Live.Root2);
	if (!TestEqual(TEXT("the provider of the editor"), Live.Provider().GetName(), FName(TEXT("AVCS")))
		|| !TestTrue(TEXT("Connect"), Live.Run(ISourceControlOperation::Create<FConnect>(), {})))
	{
		return false;
	}
	const FString NameA = TEXT("/Game/Ops/BP_A");
	const FString FileA = FLive::FileOf(NameA);
	const FString RelativeA = TEXT("Content/Ops/BP_A.uasset");

	UBlueprint* A = Live.NewBlueprint(NameA);
	Live.Run(ISourceControlOperation::Create<FMarkForAdd>(), {FileA});
	TestTrue(TEXT("submit a new asset"), Live.Submit({FileA}, TEXT("A")));

	// M4: check out.
	TestTrue(TEXT("M4 can check out"), FLive::State(FileA)->CanCheckout() && IFileManager::Get().IsReadOnly(*FileA));
	TestTrue(TEXT("M4 check out"), Live.Run(ISourceControlOperation::Create<FCheckOut>(), {FileA}));
	TestTrue(TEXT("M4 locked by me and writable"), FLive::State(FileA)->IsCheckedOut() && !IFileManager::Get().IsReadOnly(*FileA));
	Live.Call(Live.Second, Live.Root2, TEXT("sync.run"), {});
	TestTrue(TEXT("M4 the second user sees the lock"), FLive::Eventually([&]() { return Live.SecondStatus(RelativeA)->HasTypedField<EJson::Object>(TEXT("lock")); }));

	// M3: a lock of another user arrives by itself, with nobody asking.
	{
		const auto Cached = [&]()
		{
			Live.Provider().Tick();
			TArray<FSourceControlStateRef> Now;
			Live.Provider().GetState(TArray<FString>{FileA}, Now, EStateCacheUsage::Use);
			return Now[0];
		};
		Live.Run(ISourceControlOperation::Create<FRevert>(), {FileA});
		Live.Call(Live.Second, Live.Root2, TEXT("sync.run"), {});
		const double Locked = FPlatformTime::Seconds();
		Live.Call(Live.Second, Live.Root2, TEXT("locks.acquire"), {Live.Root2 / RelativeA});
		TestTrue(TEXT("M3 seen"), FLive::Eventually([&]() { return Cached()->IsCheckedOutOther(); }));
		const double Seconds = FPlatformTime::Seconds() - Locked;
		FString Who;
		Cached()->IsCheckedOutOther(&Who);
		AddInfo(FString::Printf(TEXT("M3 after %.1f s: %s"), Seconds, *Who));
		TestTrue(TEXT("M3 within 3 s"), Seconds <= 3.0 && Who.Contains(TEXT("Пётр")));
		Live.Call(Live.Second, Live.Root2, TEXT("locks.release"), {Live.Root2 / RelativeA});
		TestTrue(TEXT("M3 the release too"), FLive::Eventually([&]() { return !Cached()->IsCheckedOutOther(); }));
		Live.Run(ISourceControlOperation::Create<FCheckOut>(), {FileA});
	}

	// M6: submit releases the lock, the second user is outdated.
	FLive::AddVariable(A, TEXT("Speed"));
	Live.Save(A);
	TestTrue(TEXT("M6 submit"), Live.Submit({FileA}, TEXT("Speed")));
	TestTrue(TEXT("M6 the lock is released"), !FLive::State(FileA)->IsCheckedOut() && IFileManager::Get().IsReadOnly(*FileA));
	TestTrue(TEXT("M6 the second user is outdated"), FLive::Eventually([&]() { return Live.SecondStatus(RelativeA)->GetStringField(TEXT("remote")) == TEXT("outdated"); }));

	// M5: a lock of another user.
	Live.Call(Live.Second, Live.Root2, TEXT("sync.run"), {});
	Live.Call(Live.Second, Live.Root2, TEXT("locks.acquire"), {Live.Root2 / RelativeA});
	TestTrue(TEXT("M5 their lock is seen"), FLive::Eventually([&]() { return FLive::State(FileA)->IsCheckedOutOther(); }));
	FString Errors;
	TestFalse(TEXT("M5 check out refused"), Live.Run(ISourceControlOperation::Create<FCheckOut>(), {FileA}, &Errors));
	AddInfo(Errors);
	TestTrue(TEXT("M5 the owner is named"), Errors.Contains(TEXT("Пётр")));
	Live.Call(Live.Second, Live.Root2, TEXT("locks.release"), {Live.Root2 / RelativeA});
	TestTrue(TEXT("their lock is gone"), FLive::Eventually([&]() { return !FLive::State(FileA)->IsCheckedOutOther(); }));

	// M11: revert of a changed and locked asset, as the content browser does it.
	const TArray<uint8> Before = Bytes(FileA);
	Live.Run(ISourceControlOperation::Create<FCheckOut>(), {FileA});
	FLive::AddVariable(A, TEXT("Height"));
	Live.Save(A);
	TestTrue(TEXT("M11 changed"), FLive::Eventually([&]() { return FLive::State(FileA)->IsModified(); }));
	TestTrue(TEXT("M11 revert"), USourceControlHelpers::RevertAndReloadPackages({NameA}));
	TestTrue(TEXT("M11 the content is back"), Bytes(FileA) == Before);
	TestTrue(TEXT("M11 the lock is released"), !FLive::State(FileA)->IsCheckedOut() && IFileManager::Get().IsReadOnly(*FileA));
	A = LoadObject<UBlueprint>(nullptr, *(NameA + TEXT(".BP_A")));
	if (!TestNotNull(TEXT("M11 reloaded"), A))
	{
		return false;
	}
	TestEqual(TEXT("M11 the editor has the old content"), A->NewVariables.Num(), 1);

	// M7: a Sync to an older version and back reloads a loaded asset.
	const auto SyncAndReload = [&](const TCHAR* Revision)
	{
		return USourceControlHelpers::ApplyOperationAndReloadPackages({NameA},
			[&](const TArray<FString>& Files)
			{
				const TSharedRef<FSync> Sync = ISourceControlOperation::Create<FSync>();
				Sync->SetRevision(Revision);
				return Live.Run(Sync, Files);
			}, false);
	};
	// The first version of the asset: other tests may have committed before it.
	FString First;
	{
		const TSharedRef<FUpdateStatus> Update = ISourceControlOperation::Create<FUpdateStatus>();
		Update->SetUpdateHistory(true);
		Live.Run(Update, {FileA});
		TArray<FSourceControlStateRef> Now;
		Live.Provider().GetState(TArray<FString>{FileA}, Now, EStateCacheUsage::Use);
		if (!TestTrue(TEXT("M7 history"), Now[0]->GetHistorySize() > 0))
		{
			return false;
		}
		First = Now[0]->GetHistoryItem(Now[0]->GetHistorySize() - 1)->GetRevision();
	}
	TestTrue(TEXT("M7 sync back"), SyncAndReload(*First));
	A = LoadObject<UBlueprint>(nullptr, *(NameA + TEXT(".BP_A")));
	TestTrue(TEXT("M7 the old content in the editor"), A != nullptr && A->NewVariables.Num() == 0);
	TestTrue(TEXT("M7 not the latest"), FLive::Eventually([&]() { return !FLive::State(FileA)->IsCurrent(); }));
	TestTrue(TEXT("M7 sync to the latest"), SyncAndReload(TEXT("")));
	A = LoadObject<UBlueprint>(nullptr, *(NameA + TEXT(".BP_A")));
	TestTrue(TEXT("M7 the new content in the editor"), A != nullptr && A->NewVariables.Num() == 1);

	// M12: an asset deleted before it was submitted leaves nothing.
	const FString NameB = TEXT("/Game/Ops/BP_B");
	const FString FileB = FLive::FileOf(NameB);
	UBlueprint* B = Live.NewBlueprint(NameB);
	Live.Run(ISourceControlOperation::Create<FMarkForAdd>(), {FileB});
	TestTrue(TEXT("M12 added"), FLive::Eventually([&]() { return FLive::State(FileB)->IsAdded(); }));
	TestEqual(TEXT("M12 deleted"), ObjectTools::ForceDeleteObjects({B}, false), 1);
	TestFalse(TEXT("M12 no file"), IFileManager::Get().FileExists(*FileB));
	const auto Ghost = [&]()
	{
		const TSharedPtr<FJsonObject> Changes = Live.Call(FAVCSAgentEnvironment::FromSystem(),
			FPaths::ConvertRelativePathToFull(FPaths::ProjectDir()), TEXT("changes.list"), {});
		for (const TCHAR* List : {TEXT("changes"), TEXT("excluded"), TEXT("conflicts")})
		{
			const TArray<TSharedPtr<FJsonValue>>* Files = nullptr;
			if (Changes->TryGetArrayField(List, Files))
			{
				for (const TSharedPtr<FJsonValue>& File : *Files)
				{
					if (File->AsObject()->GetStringField(TEXT("path")).Contains(TEXT("BP_B")))
					{
						return true;
					}
				}
			}
		}
		return false;
	};
	TestTrue(TEXT("M12 no ghost"), FLive::Eventually([&]() { return !Ghost(); }));

	// M13: a rename leaves a redirector and is committed as a move.
	const FString NameC = TEXT("/Game/Ops/BP_C");
	const FString FileC = FLive::FileOf(NameC);
	const bool bRenamed = FModuleManager::LoadModuleChecked<FAssetToolsModule>(TEXT("AssetTools")).Get()
		.RenameAssets({FAssetRenameData(A, TEXT("/Game/Ops"), TEXT("BP_C"))});
	TestTrue(TEXT("M13 renamed"), bRenamed);
	TestTrue(TEXT("M13 the new asset and the redirector"), IFileManager::Get().FileExists(*FileC) && IFileManager::Get().FileExists(*FileA));
	TestTrue(TEXT("M13 seen by the agent"), FLive::Eventually([&]() { return FLive::State(FileC)->IsAdded(); }));
	TestTrue(TEXT("M13 submit"), Live.Submit({FileA, FileC}, TEXT("rename")));
	const TSharedRef<FUpdateStatus> History = ISourceControlOperation::Create<FUpdateStatus>();
	History->SetUpdateHistory(true);
	Live.Run(History, {FileC});
	TArray<FSourceControlStateRef> States;
	Live.Provider().GetState(TArray<FString>{FileC}, States, EStateCacheUsage::Use);
	if (TestTrue(TEXT("M13 history of the new asset"), States[0]->GetHistorySize() > 0))
	{
		AddInfo(TEXT("M13 action of the new asset: ") + States[0]->GetHistoryItem(0)->GetAction());
	}
	TestTrue(TEXT("M13 sync of the second user"), FLive::Eventually([&]()
	{
		Live.Call(Live.Second, Live.Root2, TEXT("sync.run"), {});
		return IFileManager::Get().FileExists(*(Live.Root2 / TEXT("Content/Ops/BP_C.uasset")))
			&& IFileManager::Get().FileExists(*(Live.Root2 / RelativeA));
	}));

	// M17: a submit of 2000 files.
	TArray<FString> Many;
	for (int32 Index = 0; Index < 2000; ++Index)
	{
		const FString File = FPaths::ConvertRelativePathToFull(FPaths::ProjectContentDir())
			/ FString::Printf(TEXT("Bulk/%02d/f%04d.bin"), Index / 100, Index);
		FFileHelper::SaveStringToFile(FString::Printf(TEXT("file %d"), Index), *File);
		Many.Add(File);
	}
	double Start = FPlatformTime::Seconds();
	TestTrue(TEXT("M17 submit of 2000 files"), Live.Submit(Many, TEXT("many")));
	AddInfo(FString::Printf(TEXT("M17 %.1f s"), FPlatformTime::Seconds() - Start));
	Start = FPlatformTime::Seconds();
	TestTrue(TEXT("M17 their states"), !FLive::State(Many[1999])->IsModified());

	// M16: a sync cancelled in the middle leaves a copy that syncs again.
	TArray<FString> Large;
	TArray<uint8> Block;
	Block.SetNumUninitialized(32 * 1024 * 1024);
	for (int32 Index = 0; Index < 20; ++Index)
	{
		for (int32 Offset = 0; Offset < Block.Num(); Offset += 4)
		{
			const uint32 Value = static_cast<uint32>(FMath::Rand()) ^ (static_cast<uint32>(FMath::Rand()) << 16);
			FMemory::Memcpy(Block.GetData() + Offset, &Value, 4);
		}
		const FString File = Live.Root2 / FString::Printf(TEXT("Content/Large/%02d.bin"), Index);
		FFileHelper::SaveArrayToFile(Block, *File);
		Large.Add(File);
	}
	Live.Call(Live.Second, Live.Root2, TEXT("sync.run"), {});
	{
		const FAVCSAgentClient Client(Live.Second);
		const TSharedRef<FJsonObject> Find = MakeShared<FJsonObject>();
		Find->SetStringField(TEXT("path"), Live.Root2);
		TSharedPtr<FJsonObject> Result;
		FAVCSError Error;
		Client.Call(TEXT("workspace.find"), Find, Result, Error);
		const TSharedRef<FJsonObject> Commit = MakeShared<FJsonObject>();
		Commit->SetStringField(TEXT("workspace_id"), Result->GetStringField(TEXT("id")));
		Commit->SetArrayField(TEXT("paths"), {MakeShared<FJsonValueString>(Live.Root2 / TEXT("Content/Large"))});
		Commit->SetStringField(TEXT("message"), TEXT("large"));
		Commit->SetStringField(TEXT("op_id"), FGuid::NewGuid().ToString(EGuidFormats::DigitsWithHyphensLower));
		TestTrue(TEXT("M16 the second user commits 640 MB"), Client.Call(TEXT("commit.create"), Commit, Result, Error));
	}
	const FString Folder = FPaths::ConvertRelativePathToFull(FPaths::ProjectContentDir()) / TEXT("Large");
	const auto Arrived = [&Folder]()
	{
		TArray<FString> Found;
		IFileManager::Get().FindFiles(Found, *(Folder / TEXT("*.bin")), true, false);
		return Found.Num();
	};
	const TSharedRef<FSync> Cancelled = ISourceControlOperation::Create<FSync>();
	bool bDone = false;
	ECommandResult::Type Outcome = ECommandResult::Succeeded;
	Start = FPlatformTime::Seconds();
	Live.Provider().Execute(Cancelled, TArray<FString>(), EConcurrency::Asynchronous,
		FSourceControlOperationComplete::CreateLambda([&](const FSourceControlOperationRef&, ECommandResult::Type Result)
		{
			bDone = true;
			Outcome = Result;
		}));
	FPlatformProcess::Sleep(0.5f);
	TestTrue(TEXT("M16 can be cancelled"), Live.Provider().CanCancelOperation(Cancelled));
	Live.Provider().CancelOperation(Cancelled);
	TestTrue(TEXT("M16 ends"), FLive::Eventually([&]()
	{
		Live.Provider().Tick();
		return bDone;
	}));
	TestEqual(TEXT("M16 cancelled"), Outcome, ECommandResult::Cancelled);
	AddInfo(FString::Printf(TEXT("M16 cancelled after %.1f s, %d of 20 files"), FPlatformTime::Seconds() - Start, Arrived()));
	TestTrue(TEXT("M16 sync again"), Live.Run(ISourceControlOperation::Create<FSync>(), {}));
	TestEqual(TEXT("M16 all the files"), Arrived(), 20);
	TestTrue(TEXT("M16 the same content"), Bytes(Folder / TEXT("19.bin")) == Bytes(Large[19]));
	return true;
}

// M15: the server is off. Runs only when AVCS_TEST_OFFLINE=1.
IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSLiveOfflineTest, "AVCS.LiveOps.ServerOff", AVCS_TEST_FLAGS)

bool FAVCSLiveOfflineTest::RunTest(const FString& Parameters)
{
	if (FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_TEST_OFFLINE")) != TEXT("1"))
	{
		AddInfo(TEXT("skipped: AVCS_TEST_OFFLINE is not set"));
		return true;
	}
	AddExpectedError(TEXT("SourceControl"), EAutomationExpectedErrorFlags::Contains, 0);
	FLive Live(*this);
	const FString File = FLive::FileOf(TEXT("/Game/Ops/BP_C"));
	TestTrue(TEXT("Connect"), Live.Run(ISourceControlOperation::Create<FConnect>(), {}));
	TestTrue(TEXT("statuses work"), Live.Run(ISourceControlOperation::Create<FUpdateStatus>(), {File}));
	FString Errors;
	TestFalse(TEXT("check out fails"), Live.Run(ISourceControlOperation::Create<FCheckOut>(), {File}, &Errors));
	AddInfo(Errors);
	TestTrue(TEXT("with a clear text"), Errors.Contains(TEXT("Нет связи с сервером AVCS")));
	return true;
}

#endif
