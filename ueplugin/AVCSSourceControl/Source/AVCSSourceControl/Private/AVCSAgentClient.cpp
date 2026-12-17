#include "AVCSAgentClient.h"

#include "HAL/PlatformMisc.h"
#include "HAL/PlatformProcess.h"
#include "Interfaces/IPluginManager.h"
#include "Misc/FileHelper.h"
#include "Misc/Paths.h"
#include "Policies/CondensedJsonPrintPolicy.h"
#include "Serialization/JsonReader.h"
#include "Serialization/JsonSerializer.h"
#include "Serialization/JsonWriter.h"

#if PLATFORM_WINDOWS
#include "Windows/WindowsPlatformMisc.h"
#include "Windows/AllowWindowsPlatformTypes.h"
#include "Windows/WindowsHWrapper.h"
#include "Windows/HideWindowsPlatformTypes.h"
#endif

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

DEFINE_LOG_CATEGORY_STATIC(LogAVCSAgent, Log, All);

namespace
{
	/** The largest frame of the protocol (04 §11.2). */
	constexpr uint32 MaxFrame = 64 * 1024 * 1024;
	constexpr double StartTimeoutSec = 10.0;
	constexpr float StartPollSec = 0.2f;
	constexpr DWORD WaitStepMs = 500;

	bool Fail(FAVCSError& OutError, const TCHAR* Code, const FText& Message)
	{
		OutError.Code = Code;
		OutError.Message = Message.ToString();
		OutError.Details.Reset();
		return false;
	}

	bool Unavailable(FAVCSError& OutError)
	{
		return Fail(OutError, AVCSErrorCode::AgentUnavailable, LOCTEXT("AgentUnavailable", "Нет связи с агентом AVCS"));
	}

	bool IsLongMethod(const FString& Method)
	{
		// They are cancelled with ops.cancel, not given up after a time.
		return Method == TEXT("sync.run") || Method == TEXT("commit.create") || Method == TEXT("changes.revert")
			|| Method == TEXT("conflicts.resolve") || Method == TEXT("files.export_revision");
	}

	/** Reads and writes of one overlapped connection that can be given up. */
	class FPipeStream
	{
	public:
		FPipeStream(HANDLE InPipe, const std::atomic<bool>* InCancel, float TimeoutSec)
			: Pipe(InPipe)
			, Event(::CreateEventW(nullptr, Windows::TRUE, Windows::FALSE, nullptr))
			, Cancel(InCancel)
			, Deadline(TimeoutSec > 0 ? FPlatformTime::Seconds() + TimeoutSec : 0.0)
		{
		}

		~FPipeStream()
		{
			if (Event != nullptr)
			{
				::CloseHandle(Event);
			}
			::CloseHandle(Pipe);
		}

		bool Write(const void* Data, uint32 Size)
		{
			return Transfer(const_cast<void*>(Data), Size, true);
		}

		bool Read(void* Data, uint32 Size)
		{
			return Transfer(Data, Size, false);
		}

		bool WasCancelled() const
		{
			return bCancelled;
		}

	private:
		bool Transfer(void* Data, uint32 Size, bool bWrite)
		{
			uint8* Next = static_cast<uint8*>(Data);
			while (Size > 0)
			{
				OVERLAPPED Overlapped = {};
				Overlapped.hEvent = Event;
				DWORD Done = 0;
				const BOOL bStarted = bWrite
					? ::WriteFile(Pipe, Next, Size, nullptr, &Overlapped)
					: ::ReadFile(Pipe, Next, Size, nullptr, &Overlapped);
				if (!bStarted && ::GetLastError() != ERROR_IO_PENDING)
				{
					return false;
				}
				while (::WaitForSingleObject(Event, WaitStepMs) == WAIT_TIMEOUT)
				{
					bCancelled = Cancel != nullptr && Cancel->load();
					if (bCancelled || (Deadline > 0 && FPlatformTime::Seconds() > Deadline))
					{
						// The buffer must be free of the request before it goes away.
						::CancelIoEx(Pipe, &Overlapped);
						::GetOverlappedResult(Pipe, &Overlapped, &Done, Windows::TRUE);
						return false;
					}
				}
				if (!::GetOverlappedResult(Pipe, &Overlapped, &Done, Windows::FALSE) || Done == 0)
				{
					return false;
				}
				Next += Done;
				Size -= Done;
			}
			return true;
		}

		HANDLE Pipe;
		HANDLE Event;
		const std::atomic<bool>* Cancel;
		double Deadline;
		bool bCancelled = false;
	};

	bool SendMessage_(FPipeStream& Stream, const TSharedRef<FJsonObject>& Message)
	{
		FString Json;
		const TSharedRef<TJsonWriter<TCHAR, TCondensedJsonPrintPolicy<TCHAR>>> Writer =
			TJsonWriterFactory<TCHAR, TCondensedJsonPrintPolicy<TCHAR>>::Create(&Json);
		if (!FJsonSerializer::Serialize(Message, Writer))
		{
			return false;
		}
		const FTCHARToUTF8 Utf8(*Json, Json.Len());
		const uint32 Length = static_cast<uint32>(Utf8.Length());
		// Windows is little-endian, as the frames are.
		return Length <= MaxFrame && Stream.Write(&Length, sizeof(Length)) && Stream.Write(Utf8.Get(), Length);
	}

	bool ReceiveMessage(FPipeStream& Stream, TSharedPtr<FJsonObject>& OutMessage)
	{
		uint32 Length = 0;
		if (!Stream.Read(&Length, sizeof(Length)) || Length == 0 || Length > MaxFrame)
		{
			return false;
		}
		TArray<uint8> Bytes;
		Bytes.SetNumUninitialized(Length);
		if (!Stream.Read(Bytes.GetData(), Length))
		{
			return false;
		}
		const FUTF8ToTCHAR Text(reinterpret_cast<const ANSICHAR*>(Bytes.GetData()), Bytes.Num());
		FString Json;
		Json.AppendChars(Text.Get(), Text.Length());
		return FJsonSerializer::Deserialize(TJsonReaderFactory<>::Create(Json), OutMessage) && OutMessage.IsValid();
	}
}

FAVCSAgentEnvironment FAVCSAgentEnvironment::FromSystem()
{
	FAVCSAgentEnvironment Environment;
	Environment.PipeName = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_PIPE_NAME"));
	Environment.AgentHome = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_AGENT_HOME"));
	if (Environment.AgentHome.IsEmpty())
	{
		Environment.AgentHome = FPlatformMisc::GetEnvironmentVariable(TEXT("LOCALAPPDATA")) / TEXT("AVCS");
	}
	Environment.bNoAutostart = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_NO_AUTOSTART")) == TEXT("1");
	return Environment;
}

FAVCSAgentClient::FAVCSAgentClient(FAVCSAgentEnvironment InEnvironment)
	: Environment(MoveTemp(InEnvironment))
{
}

FString FAVCSAgentClient::FindPipeName() const
{
	if (!Environment.PipeName.IsEmpty())
	{
		return Environment.PipeName;
	}
	FString Json;
	TSharedPtr<FJsonObject> Endpoint;
	FString Pipe;
	if (FFileHelper::LoadFileToString(Json, *(Environment.AgentHome / TEXT("agent-endpoint.json")))
		&& FJsonSerializer::Deserialize(TJsonReaderFactory<>::Create(Json), Endpoint) && Endpoint.IsValid())
	{
		Endpoint->TryGetStringField(TEXT("pipe"), Pipe);
	}
	return Pipe;
}

void* FAVCSAgentClient::OpenPipe() const
{
	const FString Name = FindPipeName();
	if (Name.IsEmpty())
	{
		return nullptr;
	}
	for (int32 Attempt = 0; Attempt < 3; ++Attempt)
	{
		// Until the agent runs, another process may take the name of its pipe: it must
		// not act as the user (06 §10). The Go clients (go-winio) connect the same way.
		const HANDLE Pipe = ::CreateFileW(*Name, GENERIC_READ | GENERIC_WRITE, 0, nullptr, OPEN_EXISTING,
			FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS, nullptr);
		if (Pipe != INVALID_HANDLE_VALUE)
		{
			return Pipe;
		}
		if (::GetLastError() != ERROR_PIPE_BUSY)
		{
			break;
		}
		::WaitNamedPipeW(*Name, 2000);
	}
	return nullptr;
}

bool FAVCSAgentClient::EnsureAgentRunning(FAVCSError& OutError) const
{
	if (void* Pipe = OpenPipe())
	{
		::CloseHandle(Pipe);
		return true;
	}
	if (Environment.bNoAutostart)
	{
		return Unavailable(OutError);
	}
	FString InstallDir = Environment.InstallDir;
	if (InstallDir.IsEmpty()
		&& (!FWindowsPlatformMisc::QueryRegKey(HKEY_CURRENT_USER, TEXT("Software\\AVCS"), TEXT("InstallDir"), InstallDir)
			|| InstallDir.IsEmpty()))
	{
		return Fail(OutError, AVCSErrorCode::AgentUnavailable,
			LOCTEXT("NotInstalled", "AVCS не установлен на этом компьютере"));
	}
	FProcHandle Process = FPlatformProcess::CreateProc(*(InstallDir / TEXT("avcs-agent.exe")), TEXT(""),
		true, true, true, nullptr, 0, nullptr, nullptr);
	if (!Process.IsValid())
	{
		UE_LOG(LogAVCSAgent, Warning, TEXT("cannot start the agent in %s"), *InstallDir);
		return Unavailable(OutError);
	}
	FPlatformProcess::CloseProc(Process);
	const double Deadline = FPlatformTime::Seconds() + StartTimeoutSec;
	while (FPlatformTime::Seconds() < Deadline)
	{
		FPlatformProcess::Sleep(StartPollSec);
		if (void* Pipe = OpenPipe())
		{
			::CloseHandle(Pipe);
			return true;
		}
	}
	return Unavailable(OutError);
}

bool FAVCSAgentClient::Call(const FString& Method, const TSharedRef<FJsonObject>& Params,
	TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError,
	TFunction<void(const TSharedPtr<FJsonObject>&)> OnProgress,
	const std::atomic<bool>* CancelFlag, float TimeoutSec) const
{
	OutResult.Reset();
	void* Pipe = OpenPipe();
	if (Pipe == nullptr)
	{
		if (!EnsureAgentRunning(OutError))
		{
			return false;
		}
		Pipe = OpenPipe();
		if (Pipe == nullptr)
		{
			return Unavailable(OutError);
		}
	}
	FPipeStream Stream(Pipe, CancelFlag, IsLongMethod(Method) ? 0.f : TimeoutSec);

	const TSharedRef<FJsonObject> Request = MakeShared<FJsonObject>();
	Request->SetStringField(TEXT("id"), TEXT("1"));
	Request->SetStringField(TEXT("method"), Method);
	Request->SetObjectField(TEXT("params"), Params);

	const auto Lost = [&Stream, &OutError, &Method]()
	{
		if (Stream.WasCancelled())
		{
			return Fail(OutError, AVCSErrorCode::Cancelled, LOCTEXT("Cancelled", "Операция отменена"));
		}
		// The parameters and the answers are not logged: they may hold secrets.
		UE_LOG(LogAVCSAgent, Warning, TEXT("the connection is lost during %s"), *Method);
		return Unavailable(OutError);
	};

	if (!SendMessage_(Stream, Request))
	{
		return Lost();
	}
	for (;;)
	{
		TSharedPtr<FJsonObject> Message;
		FString Id;
		if (!ReceiveMessage(Stream, Message) || !Message->TryGetStringField(TEXT("id"), Id) || Id != TEXT("1"))
		{
			return Lost();
		}
		const TSharedPtr<FJsonObject>* Object = nullptr;
		if (Message->TryGetObjectField(TEXT("progress"), Object))
		{
			if (OnProgress)
			{
				OnProgress(*Object);
			}
			continue;
		}
		if (Message->TryGetObjectField(TEXT("error"), Object))
		{
			OutError = FAVCSError();
			(*Object)->TryGetStringField(TEXT("code"), OutError.Code);
			(*Object)->TryGetStringField(TEXT("message"), OutError.Message);
			const TSharedPtr<FJsonObject>* Details = nullptr;
			if ((*Object)->TryGetObjectField(TEXT("details"), Details))
			{
				OutError.Details = *Details;
			}
			return false;
		}
		if (Message->TryGetObjectField(TEXT("result"), Object))
		{
			OutResult = *Object;
			return true;
		}
		return Lost();
	}
}

void FAVCSAgentClient::Listen(const TSharedRef<FJsonObject>& Params, const std::atomic<bool>& Stop,
	TFunctionRef<void()> OnSubscribed,
	TFunctionRef<void(const FString& Event, const TSharedPtr<FJsonObject>& Data)> OnEvent) const
{
	void* Pipe = OpenPipe();
	if (Pipe == nullptr)
	{
		return;
	}
	// No timeout: a quiet copy sends nothing for hours.
	FPipeStream Stream(Pipe, &Stop, 0.f);
	const TSharedRef<FJsonObject> Request = MakeShared<FJsonObject>();
	Request->SetStringField(TEXT("id"), TEXT("1"));
	Request->SetStringField(TEXT("method"), TEXT("events.subscribe"));
	Request->SetObjectField(TEXT("params"), Params);

	TSharedPtr<FJsonObject> Message;
	const TSharedPtr<FJsonObject>* Object = nullptr;
	if (!SendMessage_(Stream, Request) || !ReceiveMessage(Stream, Message) || !Message->TryGetObjectField(TEXT("result"), Object))
	{
		return;
	}
	OnSubscribed();
	while (!Stop && ReceiveMessage(Stream, Message))
	{
		FString Event;
		if (Message->TryGetStringField(TEXT("event"), Event) && Message->TryGetObjectField(TEXT("data"), Object))
		{
			OnEvent(Event, *Object);
		}
	}
}

bool FAVCSAgentClient::Hello(TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError) const
{
	const TSharedPtr<IPlugin> Plugin = IPluginManager::Get().FindPlugin(TEXT("AVCSSourceControl"));
	const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
	Params->SetStringField(TEXT("client"), TEXT("ue-plugin"));
	Params->SetStringField(TEXT("client_version"),
		Plugin.IsValid() ? Plugin->GetDescriptor().VersionName : FString(TEXT("unknown")));
	return Call(TEXT("agent.hello"), Params, OutResult, OutError);
}

#undef LOCTEXT_NAMESPACE
