#include "AVCSWorkers.h"

#include "AVCSSourceControlCommand.h"
#include "AVCSSourceControlProvider.h"
#include "Dom/JsonValue.h"
#include "HAL/FileManager.h"
#include "Misc/Paths.h"
#include "SourceControlOperations.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

namespace
{
	constexpr int32 HistoryLimit = 100;
	/** The paths shown in one message; a sync may fail on thousands. */
	constexpr int32 PathsInMessage = 20;

	bool Fail(FAVCSSourceControlCommand& Command, const FAVCSError& Error)
	{
		Command.ResultInfo.ErrorMessages.Add(AVCSErrorText(Error));
		return false;
	}

	TArray<TSharedPtr<FJsonValue>> ToJson(const TArray<FString>& Strings)
	{
		TArray<TSharedPtr<FJsonValue>> Values;
		for (const FString& String : Strings)
		{
			Values.Add(MakeShared<FJsonValueString>(String));
		}
		return Values;
	}

	FString ListPaths(const TArray<FString>& Paths)
	{
		FString List = FString::Join(TArray<FString>(Paths.GetData(), FMath::Min(Paths.Num(), PathsInMessage)), TEXT("\n"));
		if (Paths.Num() > PathsInMessage)
		{
			List += TEXT("\n…");
		}
		return List;
	}

	/**
	 * The "failed" of a result of the agent becomes errors, each file with its own;
	 * a sync puts the busy ones into one message (06 §5). True when nothing has failed.
	 */
	bool ReportFailed(FAVCSSourceControlCommand& Command, const FJsonObject& Result, bool bSync = false)
	{
		const TArray<TSharedPtr<FJsonValue>>* Failed = nullptr;
		if (!Result.TryGetArrayField(TEXT("failed"), Failed) || Failed->IsEmpty())
		{
			return true;
		}
		TArray<FString> Busy;
		for (const TSharedPtr<FJsonValue>& Value : *Failed)
		{
			const TSharedPtr<FJsonObject> Failure = Value->AsObject();
			if (!Failure.IsValid())
			{
				continue;
			}
			FString Path, Code, Message;
			Failure->TryGetStringField(TEXT("path"), Path);
			Failure->TryGetStringField(TEXT("code"), Code);
			Failure->TryGetStringField(TEXT("message"), Message);
			if (bSync && Code == TEXT("FILE_IN_USE"))
			{
				Busy.Add(Path);
			}
			else
			{
				Command.ResultInfo.ErrorMessages.Add(FText::FromString(Path + TEXT(": ") + Message));
			}
		}
		if (!Busy.IsEmpty())
		{
			Command.ResultInfo.ErrorMessages.Add(FText::Format(LOCTEXT("SyncBusy",
				"Не удалось обновить {0} файлов: они открыты в редакторе. Закройте уровень или ассеты и повторите Sync\n{1}"),
				Busy.Num(), FText::FromString(ListPaths(Busy))));
		}
		return false;
	}

	/** What every operation needs: the copy, the agent, and the statuses to put into the cache. */
	class FAVCSWorker : public IAVCSSourceControlWorker
	{
	public:
		FAVCSWorker(FAVCSSourceControlProvider& InProvider, const TCHAR* InName)
			: Provider(InProvider)
			, Call(InProvider.GetAgentCall())
			, Workspace(InProvider.GetWorkspace())
			, ProjectDir(FPaths::ConvertRelativePathToFull(FPaths::ProjectDir()))
			, Name(InName)
		{
		}

		virtual FName GetName() const override
		{
			return Name;
		}

		virtual bool UpdateStates() const override
		{
			const FDateTime Now = FDateTime::Now();
			for (const FEntry& Entry : Entries)
			{
				const FAVCSStateRef State = Provider.GetStateInternal(Entry.Status.File);
				State->Status = Entry.Status;
				State->TimeStamp = Now;
				State->bEnforceReadonly = Workspace.bEnforceReadonly;
				// Without include_history the history got before stays.
				if (bHistory)
				{
					State->History = Entry.History;
				}
			}
			return !Entries.IsEmpty();
		}

	protected:
		/** The editor also names files outside the working copy; the agent would refuse the whole request. */
		TArray<FString> InWorkspace(const TArray<FString>& Files) const
		{
			return Files.FilterByPredicate([this](const FString& File)
			{
				return File == Workspace.RootPath || File.StartsWith(Workspace.RootPath + TEXT("/"));
			});
		}

		TSharedRef<FJsonObject> Params(const TArray<FString>& Paths) const
		{
			const TSharedRef<FJsonObject> Json = MakeShared<FJsonObject>();
			Json->SetStringField(TEXT("workspace_id"), Workspace.Id);
			Json->SetArrayField(TEXT("paths"), ToJson(Paths));
			return Json;
		}

		bool Request(FAVCSSourceControlCommand& Command, const TCHAR* Method, const TSharedRef<FJsonObject>& Json,
			TSharedPtr<FJsonObject>& OutResult) const
		{
			FAVCSError Error;
			const bool bOk = Call(Method, Json, OutResult, Error,
				[&Command](const TSharedPtr<FJsonObject>& Progress) { Command.ReportProgress(Progress); });
			return bOk || Fail(Command, Error);
		}

		/** status.get of the paths, for UpdateStates. */
		bool QueryStatus(FAVCSSourceControlCommand& Command, const TArray<FString>& Paths,
			bool bOnlyInteresting = false, bool bIncludeHistory = false)
		{
			if (Paths.IsEmpty())
			{
				return true;
			}
			const TSharedRef<FJsonObject> Json = Params(Paths);
			Json->SetBoolField(TEXT("recursive"), true);
			Json->SetBoolField(TEXT("only_interesting"), bOnlyInteresting);
			Json->SetBoolField(TEXT("include_history"), bIncludeHistory);
			Json->SetNumberField(TEXT("history_limit"), HistoryLimit);

			TSharedPtr<FJsonObject> Result;
			if (!Request(Command, TEXT("status.get"), Json, Result))
			{
				return false;
			}
			const TSharedPtr<FJsonObject>* Histories = nullptr;
			Result->TryGetObjectField(TEXT("history"), Histories);
			bHistory = bIncludeHistory;

			const TArray<TSharedPtr<FJsonValue>>* Files = nullptr;
			if (!Result->TryGetArrayField(TEXT("files"), Files))
			{
				return true;
			}
			for (const TSharedPtr<FJsonValue>& Value : *Files)
			{
				const TSharedPtr<FJsonObject> File = Value->AsObject();
				if (!File.IsValid())
				{
					continue;
				}
				FEntry& Entry = Entries.AddDefaulted_GetRef();
				Entry.Status = FAVCSFileStatus::FromJson(*File);
				// The history is keyed by the path in the repository.
				FString Path;
				const TArray<TSharedPtr<FJsonValue>>* Revisions = nullptr;
				if (Histories != nullptr && File->TryGetStringField(TEXT("path"), Path)
					&& (*Histories)->TryGetArrayField(Path, Revisions))
				{
					for (const TSharedPtr<FJsonValue>& Revision : *Revisions)
					{
						Entry.History.Add(FAVCSSourceControlRevision::FromJson(*Revision->AsObject(),
							Entry.Status.File, Workspace.Id, Call));
					}
				}
			}
			return true;
		}

		FAVCSSourceControlProvider& Provider;
		const FAVCSCall Call;
		const FAVCSWorkspaceInfo Workspace;
		const FString ProjectDir;

	private:
		struct FEntry
		{
			FAVCSFileStatus Status;
			FAVCSHistory History;
		};

		const FName Name;
		TArray<FEntry> Entries;
		bool bHistory = false;
	};

	class FAVCSConnectWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSConnectWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Connect"))
			, PluginVersion(InProvider.GetPluginVersion())
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FJsonObject> Hello = MakeShared<FJsonObject>();
			Hello->SetStringField(TEXT("client"), TEXT("ue-plugin"));
			Hello->SetStringField(TEXT("client_version"), PluginVersion);
			TSharedPtr<FJsonObject> Result;
			FAVCSError Error;
			if (Call(TEXT("agent.hello"), Hello, Result, Error, nullptr))
			{
				Result->TryGetStringField(TEXT("agent_version"), AgentVersion);
				const TSharedRef<FJsonObject> Find = MakeShared<FJsonObject>();
				Find->SetStringField(TEXT("path"), ProjectDir);
				if (Call(TEXT("workspace.find"), Find, Result, Error, nullptr))
				{
					Info = FAVCSWorkspaceInfo::FromJson(*Result);
					bConnected = true;
					return true;
				}
			}
			ErrorText = AVCSErrorText(Error);
			StaticCastSharedRef<FConnect>(Command.Operation)->SetErrorText(ErrorText);
			return Fail(Command, Error);
		}

		virtual bool UpdateStates() const override
		{
			Provider.SetConnection(bConnected, Info, AgentVersion, ErrorText);
			Provider.StartListening();
			return bConnected;
		}

	private:
		const FString PluginVersion;
		FAVCSWorkspaceInfo Info;
		FString AgentVersion;
		FText ErrorText;
		bool bConnected = false;
	};

	class FAVCSUpdateStatusWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSUpdateStatusWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("UpdateStatus"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FUpdateStatus> Operation = StaticCastSharedRef<FUpdateStatus>(Command.Operation);
			return QueryStatus(Command,
				InWorkspace(Command.Files.IsEmpty() ? TArray<FString>{ProjectDir} : Command.Files),
				Operation->ShouldGetOpenedOnly(), Operation->ShouldUpdateHistory());
		}
	};

	class FAVCSCheckOutWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSCheckOutWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("CheckOut"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TArray<FString> Paths = InWorkspace(Command.Files);
			if (Paths.IsEmpty())
			{
				return true;
			}
			TSharedPtr<FJsonObject> Result;
			const bool bLocked = Request(Command, TEXT("locks.acquire"), Params(Paths), Result);
			// Also after a refusal: it tells who holds the lock.
			return QueryStatus(Command, Paths) && bLocked;
		}
	};

	class FAVCSCheckInWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSCheckInWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("CheckIn"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FCheckIn> Operation = StaticCastSharedRef<FCheckIn>(Command.Operation);
			const TArray<FString> Paths = InWorkspace(Command.Files);
			if (Paths.IsEmpty())
			{
				return true;
			}
			const TSharedRef<FJsonObject> Json = Params(Paths);
			Json->SetStringField(TEXT("message"), Operation->GetDescription().ToString());
			Json->SetArrayField(TEXT("keep_locks"), ToJson(Operation->GetKeepCheckedOut() ? Paths : TArray<FString>()));
			Json->SetStringField(TEXT("op_id"), Command.OpId);

			TSharedPtr<FJsonObject> Result;
			const bool bCommitted = Request(Command, TEXT("commit.create"), Json, Result);
			if (bCommitted)
			{
				const TSharedPtr<FJsonObject>* Commit = nullptr;
				int32 Id = 0;
				const FText Message = Result->TryGetObjectField(TEXT("commit"), Commit) && (*Commit)->TryGetNumberField(TEXT("id"), Id)
					? FText::Format(LOCTEXT("Committed", "Коммит #{0} отправлен"), FText::AsNumber(Id, &FNumberFormattingOptions::DefaultNoGrouping()))
					: LOCTEXT("OnlyUnlocked", "Изменений нет, блокировки сняты");
				Operation->SetSuccessMessage(Message);
				Command.ResultInfo.InfoMessages.Add(Message);
			}
			return QueryStatus(Command, Paths) && bCommitted;
		}
	};

	class FAVCSMarkForAddWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSMarkForAddWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("MarkForAdd"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			// A new file is added by itself; only an excluded one has to be taken back.
			const TArray<FString> Paths = InWorkspace(Command.Files);
			const TArray<FString> Excluded = Paths.FilterByPredicate([&Command](const FString& File)
			{
				const FAVCSFileStatus* Status = Command.CachedStatuses.Find(File);
				return Status != nullptr && Status->Local == TEXT("excluded");
			});
			TSharedPtr<FJsonObject> Result;
			if (!Excluded.IsEmpty() && !Request(Command, TEXT("changes.include"), Params(Excluded), Result))
			{
				return false;
			}
			return QueryStatus(Command, Paths);
		}
	};

	class FAVCSDeleteWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSDeleteWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Delete"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			bool bOk = true;
			TArray<FString> Deleted;
			for (const FString& File : InWorkspace(Command.Files))
			{
				const FAVCSFileStatus* Status = Command.CachedStatuses.Find(File);
				if (Status != nullptr && Status->bLocked && !Status->bLockedByMe)
				{
					Command.ResultInfo.ErrorMessages.Add(FText::Format(LOCTEXT("LockedByOther", "Файл заблокирован: {0} ({1})"),
						FText::FromString(Status->LockOwner), FText::FromString(Status->LockHost)));
					bOk = false;
				}
				else if (IFileManager::Get().Delete(*File, false, true, true))
				{
					Deleted.Add(File);
				}
				else
				{
					Command.ResultInfo.ErrorMessages.Add(FText::Format(
						LOCTEXT("CannotDelete", "Не удалось удалить файл: {0}"), FText::FromString(File)));
					bOk = false;
				}
			}
			if (Deleted.IsEmpty())
			{
				return bOk;
			}
			TSharedPtr<FJsonObject> Result;
			const bool bRefreshed = Request(Command, TEXT("workspace.refresh"), Params(Deleted), Result);
			return QueryStatus(Command, Deleted) && bRefreshed && bOk;
		}
	};

	class FAVCSRevertWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSRevertWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Revert"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TArray<FString> Paths = InWorkspace(Command.Files);
			if (Paths.IsEmpty())
			{
				return true;
			}
			const TSharedRef<FJsonObject> Json = Params(Paths);
			TSharedPtr<FJsonObject> Result;
			bool bOk = false;
			if (StaticCastSharedRef<FRevert>(Command.Operation)->IsSoftRevert())
			{
				// A soft revert keeps the content of the files: only the locks go.
				Json->SetBoolField(TEXT("allow_modified"), true);
				bOk = Request(Command, TEXT("locks.release"), Json, Result);
			}
			else
			{
				Json->SetBoolField(TEXT("delete_added"), false);
				Json->SetBoolField(TEXT("release_locks"), true);
				Json->SetStringField(TEXT("op_id"), Command.OpId);
				bOk = Request(Command, TEXT("changes.revert"), Json, Result) && ReportFailed(Command, *Result);
			}
			return QueryStatus(Command, Paths) && bOk;
		}
	};

	class FAVCSSyncWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSSyncWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Sync"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FSync> Operation = StaticCastSharedRef<FSync>(Command.Operation);
			const TArray<FString> Paths = InWorkspace(Command.Files);
			if (Paths.IsEmpty() && !Command.Files.IsEmpty())
			{
				return true;
			}
			const TSharedRef<FJsonObject> Json = Params(Paths);
			Json->SetStringField(TEXT("op_id"), Command.OpId);
			FString Revision = Operation->GetRevision();
			Revision.RemoveFromStart(TEXT("#"));
			if (Revision.IsNumeric())
			{
				Json->SetNumberField(TEXT("to_commit"), FCString::Atoi(*Revision));
			}

			TSharedPtr<FJsonObject> Result;
			bool bOk = Request(Command, TEXT("sync.run"), Json, Result);
			if (bOk)
			{
				const TArray<TSharedPtr<FJsonValue>>* Conflicts = nullptr;
				if (Result->TryGetArrayField(TEXT("conflicts"), Conflicts) && !Conflicts->IsEmpty())
				{
					TArray<FString> Files;
					for (const TSharedPtr<FJsonValue>& Value : *Conflicts)
					{
						Files.Add(Value->AsString());
					}
					Command.ResultInfo.InfoMessages.Add(FText::Format(
						LOCTEXT("SyncConflicts", "Есть конфликты. Разрешите их в AVCS Desktop\n{0}"), FText::FromString(ListPaths(Files))));
				}
				bOk = ReportFailed(Command, *Result, true);
			}
			return QueryStatus(Command, Paths.IsEmpty() ? InWorkspace({ProjectDir}) : Paths) && bOk;
		}
	};

	/** The history of a move is found again by the commit (04 §6.3 step 5). */
	class FAVCSCopyWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSCopyWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Copy"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			return true;
		}
	};

	class FAVCSResolveWorker : public FAVCSWorker
	{
	public:
		explicit FAVCSResolveWorker(FAVCSSourceControlProvider& InProvider)
			: FAVCSWorker(InProvider, TEXT("Resolve"))
		{
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TArray<FString> Paths = InWorkspace(Command.Files);
			if (Paths.IsEmpty())
			{
				return true;
			}
			const TSharedRef<FJsonObject> Json = Params(Paths);
			Json->SetStringField(TEXT("resolution"), TEXT("mine"));
			Json->SetStringField(TEXT("op_id"), Command.OpId);
			TSharedPtr<FJsonObject> Result;
			const bool bOk = Request(Command, TEXT("conflicts.resolve"), Json, Result) && ReportFailed(Command, *Result);
			return QueryStatus(Command, Paths) && bOk;
		}
	};

	template <typename WorkerType>
	void Register(FAVCSSourceControlProvider& Provider, const TCHAR* Name)
	{
		Provider.RegisterWorker(Name, FGetAVCSWorker::CreateLambda([&Provider]() -> FAVCSWorkerRef
		{
			return MakeShared<WorkerType, ESPMode::ThreadSafe>(Provider);
		}));
	}
}

void AVCSRegisterWorkers(FAVCSSourceControlProvider& Provider)
{
	Register<FAVCSConnectWorker>(Provider, TEXT("Connect"));
	Register<FAVCSUpdateStatusWorker>(Provider, TEXT("UpdateStatus"));
	Register<FAVCSCheckOutWorker>(Provider, TEXT("CheckOut"));
	Register<FAVCSCheckInWorker>(Provider, TEXT("CheckIn"));
	Register<FAVCSMarkForAddWorker>(Provider, TEXT("MarkForAdd"));
	Register<FAVCSDeleteWorker>(Provider, TEXT("Delete"));
	Register<FAVCSRevertWorker>(Provider, TEXT("Revert"));
	Register<FAVCSSyncWorker>(Provider, TEXT("Sync"));
	Register<FAVCSCopyWorker>(Provider, TEXT("Copy"));
	Register<FAVCSResolveWorker>(Provider, TEXT("Resolve"));
}

#undef LOCTEXT_NAMESPACE
