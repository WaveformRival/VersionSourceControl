#include "AVCSWorkers.h"

#include "AVCSSourceControlCommand.h"
#include "AVCSSourceControlProvider.h"
#include "Dom/JsonValue.h"
#include "Misc/Paths.h"
#include "SourceControlOperations.h"

namespace
{
	constexpr int32 HistoryLimit = 100;

	bool Fail(FAVCSSourceControlCommand& Command, const FAVCSError& Error)
	{
		Command.ResultInfo.ErrorMessages.Add(AVCSErrorText(Error));
		return false;
	}

	class FAVCSConnectWorker : public IAVCSSourceControlWorker
	{
	public:
		explicit FAVCSConnectWorker(FAVCSSourceControlProvider& InProvider)
			: Provider(InProvider)
			, Call(InProvider.GetAgentCall())
			, PluginVersion(InProvider.GetPluginVersion())
			, ProjectDir(FPaths::ConvertRelativePathToFull(FPaths::ProjectDir()))
		{
		}

		virtual FName GetName() const override
		{
			return TEXT("Connect");
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FJsonObject> Hello = MakeShared<FJsonObject>();
			Hello->SetStringField(TEXT("client"), TEXT("ue-plugin"));
			Hello->SetStringField(TEXT("client_version"), PluginVersion);
			TSharedPtr<FJsonObject> Result;
			FAVCSError Error;
			if (Call(TEXT("agent.hello"), Hello, Result, Error))
			{
				Result->TryGetStringField(TEXT("agent_version"), AgentVersion);
				const TSharedRef<FJsonObject> Find = MakeShared<FJsonObject>();
				Find->SetStringField(TEXT("path"), ProjectDir);
				if (Call(TEXT("workspace.find"), Find, Result, Error))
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
			return bConnected;
		}

	private:
		FAVCSSourceControlProvider& Provider;
		const FAVCSCall Call;
		const FString PluginVersion;
		const FString ProjectDir;
		FAVCSWorkspaceInfo Info;
		FString AgentVersion;
		FText ErrorText;
		bool bConnected = false;
	};

	class FAVCSUpdateStatusWorker : public IAVCSSourceControlWorker
	{
	public:
		explicit FAVCSUpdateStatusWorker(FAVCSSourceControlProvider& InProvider)
			: Provider(InProvider)
			, Call(InProvider.GetAgentCall())
			, Workspace(InProvider.GetWorkspace())
			, ProjectDir(FPaths::ConvertRelativePathToFull(FPaths::ProjectDir()))
		{
		}

		virtual FName GetName() const override
		{
			return TEXT("UpdateStatus");
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			const TSharedRef<FUpdateStatus> Operation = StaticCastSharedRef<FUpdateStatus>(Command.Operation);

			// The editor also asks about files outside the working copy, such as
			// the content of the engine; the agent would refuse the whole request.
			TArray<TSharedPtr<FJsonValue>> Paths;
			for (const FString& File : Command.Files.IsEmpty() ? TArray<FString>{ProjectDir} : Command.Files)
			{
				if (File.StartsWith(Workspace.RootPath + TEXT("/")) || File == Workspace.RootPath)
				{
					Paths.Add(MakeShared<FJsonValueString>(File));
				}
			}
			if (Paths.IsEmpty())
			{
				return true;
			}

			const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
			Params->SetStringField(TEXT("workspace_id"), Workspace.Id);
			Params->SetArrayField(TEXT("paths"), Paths);
			Params->SetBoolField(TEXT("recursive"), true);
			Params->SetBoolField(TEXT("only_interesting"), Operation->ShouldGetOpenedOnly());
			Params->SetBoolField(TEXT("include_history"), Operation->ShouldUpdateHistory());
			Params->SetNumberField(TEXT("history_limit"), HistoryLimit);

			TSharedPtr<FJsonObject> Result;
			FAVCSError Error;
			if (!Call(TEXT("status.get"), Params, Result, Error))
			{
				return Fail(Command, Error);
			}

			const TSharedPtr<FJsonObject>* Histories = nullptr;
			Result->TryGetObjectField(TEXT("history"), Histories);
			bHistory = Operation->ShouldUpdateHistory();

			const TArray<TSharedPtr<FJsonValue>>* Files = nullptr;
			if (!Result->TryGetArrayField(TEXT("files"), Files))
			{
				return true;
			}
			for (const TSharedPtr<FJsonValue>& Value : *Files)
			{
				const TSharedPtr<FJsonObject> Json = Value->AsObject();
				if (!Json.IsValid())
				{
					continue;
				}
				FEntry& Entry = Entries.AddDefaulted_GetRef();
				Entry.Status = FAVCSFileStatus::FromJson(*Json);
				// The history is keyed by the path in the repository.
				FString Path;
				const TArray<TSharedPtr<FJsonValue>>* Revisions = nullptr;
				if (Histories != nullptr && Json->TryGetStringField(TEXT("path"), Path)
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

	private:
		struct FEntry
		{
			FAVCSFileStatus Status;
			FAVCSHistory History;
		};

		FAVCSSourceControlProvider& Provider;
		const FAVCSCall Call;
		const FAVCSWorkspaceInfo Workspace;
		const FString ProjectDir;
		TArray<FEntry> Entries;
		bool bHistory = false;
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
}
