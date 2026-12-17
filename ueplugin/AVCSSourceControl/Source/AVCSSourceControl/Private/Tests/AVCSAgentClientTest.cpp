// The client of the pipe against a fake agent of one connection, and against a
// real agent (06 §10).

#include "AVCSAgentClient.h"
#include "AVCSEventListener.h"
#include "Async/Async.h"
#include "HAL/PlatformMisc.h"
#include "Misc/AutomationTest.h"
#include "Misc/Guid.h"

#if WITH_DEV_AUTOMATION_TESTS && PLATFORM_WINDOWS

#include "Windows/AllowWindowsPlatformTypes.h"
#include "Windows/WindowsHWrapper.h"
#include "Windows/HideWindowsPlatformTypes.h"

namespace
{
	/** Reads one request and answers with the frames; then waits for the client to leave. */
	class FFakeAgent
	{
	public:
		explicit FFakeAgent(TArray<FString> Frames)
			: Name(TEXT("\\\\.\\pipe\\avcs-test-") + FGuid::NewGuid().ToString())
			, Pipe(::CreateNamedPipeW(*Name, PIPE_ACCESS_DUPLEX, PIPE_TYPE_BYTE | PIPE_WAIT, 1, 65536, 65536, 0, nullptr))
		{
			Done = Async(EAsyncExecution::Thread, [this, Frames = MoveTemp(Frames)]() -> FString
			{
				::ConnectNamedPipe(Pipe, nullptr);
				const FString Request = ReadFrame();
				Level = LevelOfClient();
				for (const FString& Frame : Frames)
				{
					const FTCHARToUTF8 Utf8(*Frame, Frame.Len());
					const uint32 Length = static_cast<uint32>(Utf8.Length());
					DWORD Written = 0;
					::WriteFile(Pipe, &Length, sizeof(Length), &Written, nullptr);
					::WriteFile(Pipe, Utf8.Get(), Length, &Written, nullptr);
				}
				ReadFrame();
				return Request;
			});
		}

		/** The request, after the client has closed the connection. */
		FString Request()
		{
			return Done.Get();
		}

		/** The SECURITY_IMPERSONATION_LEVEL the client has given to the agent; -1 when unknown. */
		int32 ClientLevel()
		{
			Done.Wait();
			return Level;
		}

		~FFakeAgent()
		{
			Done.Wait();
			::CloseHandle(Pipe);
		}

		FAVCSAgentEnvironment Environment() const
		{
			FAVCSAgentEnvironment Environment;
			Environment.PipeName = Name;
			Environment.bNoAutostart = true;
			return Environment;
		}

	private:
		/** What a server of the pipe could do as its client: the level of its token. */
		int32 LevelOfClient() const
		{
			if (!::ImpersonateNamedPipeClient(Pipe))
			{
				return -1;
			}
			int32 Result = -1;
			HANDLE Token = nullptr;
			if (::OpenThreadToken(::GetCurrentThread(), TOKEN_QUERY, Windows::TRUE, &Token))
			{
				SECURITY_IMPERSONATION_LEVEL Value = SecurityAnonymous;
				DWORD Size = 0;
				if (::GetTokenInformation(Token, TokenImpersonationLevel, &Value, sizeof(Value), &Size))
				{
					Result = static_cast<int32>(Value);
				}
				::CloseHandle(Token);
			}
			else if (::GetLastError() == ERROR_CANT_OPEN_ANONYMOUS)
			{
				Result = static_cast<int32>(SecurityAnonymous);
			}
			::RevertToSelf();
			return Result;
		}

		bool ReadAll(void* Data, uint32 Size)
		{
			uint8* Next = static_cast<uint8*>(Data);
			while (Size > 0)
			{
				DWORD Read = 0;
				if (!::ReadFile(Pipe, Next, Size, &Read, nullptr) || Read == 0)
				{
					return false;
				}
				Next += Read;
				Size -= Read;
			}
			return true;
		}

		FString ReadFrame()
		{
			uint32 Length = 0;
			TArray<uint8> Bytes;
			if (ReadAll(&Length, sizeof(Length)))
			{
				Bytes.SetNumUninitialized(Length);
				ReadAll(Bytes.GetData(), Length);
			}
			const FUTF8ToTCHAR Text(reinterpret_cast<const ANSICHAR*>(Bytes.GetData()), Bytes.Num());
			FString Frame;
			Frame.AppendChars(Text.Get(), Text.Length());
			return Frame;
		}

		FString Name;
		HANDLE Pipe;
		/** Written by the thread of the agent before Done. */
		int32 Level = -1;
		TFuture<FString> Done;
	};
}

#define AVCS_TEST_FLAGS (EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientAnswersTest, "AVCS.AgentClient.Protocol.Answers", AVCS_TEST_FLAGS)

bool FAVCSClientAnswersTest::RunTest(const FString& Parameters)
{
	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	{
		FFakeAgent Agent({
			TEXT("{\"id\":\"1\",\"progress\":{\"stage\":\"upload\",\"files_done\":1}}"),
			TEXT("{\"id\":\"1\",\"result\":{\"name\":\"Вилла\"}}")});
		const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
		Params->SetStringField(TEXT("path"), TEXT("Content/Дом.uasset"));
		int32 Progress = 0;
		const bool bOk = FAVCSAgentClient(Agent.Environment()).Call(TEXT("status.get"), Params, Result, Error,
			[&Progress](const TSharedPtr<FJsonObject>&) { ++Progress; });
		TestTrue(TEXT("the call succeeds"), bOk);
		TestEqual(TEXT("progress frames"), Progress, 1);
		if (bOk)
		{
			TestEqual(TEXT("text in UTF-8"), Result->GetStringField(TEXT("name")), FString(TEXT("Вилла")));
		}
		const FString Request = Agent.Request();
		TestEqual(TEXT("the request"), Request,
			FString(TEXT("{\"id\":\"1\",\"method\":\"status.get\",\"params\":{\"path\":\"Content/Дом.uasset\"}}")));
	}
	{
		FFakeAgent Agent({TEXT("{\"id\":\"1\",\"error\":{\"code\":\"LOCKED_BY_OTHER\",\"message\":\"занят\",\"details\":{\"owner\":\"ivan\"}}}")});
		TestFalse(TEXT("an error fails the call"),
			FAVCSAgentClient(Agent.Environment()).Call(TEXT("locks.acquire"), MakeShared<FJsonObject>(), Result, Error));
		TestEqual(TEXT("code"), Error.Code, FString(TEXT("LOCKED_BY_OTHER")));
		TestTrue(TEXT("details"), Error.Details.IsValid() && Error.Details->GetStringField(TEXT("owner")) == TEXT("ivan"));
	}
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientNoImpersonationTest, "AVCS.AgentClient.Protocol.NoImpersonation", AVCS_TEST_FLAGS)

bool FAVCSClientNoImpersonationTest::RunTest(const FString& Parameters)
{
	// Until the agent runs, any local process may serve the name of its pipe (06 §10).
	FFakeAgent Agent({TEXT("{\"id\":\"1\",\"result\":{}}")});
	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	TestTrue(TEXT("the call succeeds"),
		FAVCSAgentClient(Agent.Environment()).Call(TEXT("agent.hello"), MakeShared<FJsonObject>(), Result, Error));
	const int32 Level = Agent.ClientLevel();
	AddInfo(FString::Printf(TEXT("the level of the client for the server of the pipe: %d"), Level));
	TestEqual(TEXT("the server of the pipe gets an anonymous client"), Level, static_cast<int32>(SecurityAnonymous));
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientGivesUpTest, "AVCS.AgentClient.Protocol.GivesUp", AVCS_TEST_FLAGS)

bool FAVCSClientGivesUpTest::RunTest(const FString& Parameters)
{
	AddExpectedError(TEXT("the connection is lost"), EAutomationExpectedErrorFlags::Contains, 1);
	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	{
		FFakeAgent Agent({});
		TestFalse(TEXT("a silent agent times out"), FAVCSAgentClient(Agent.Environment()).Call(
			TEXT("status.get"), MakeShared<FJsonObject>(), Result, Error, nullptr, nullptr, 0.2f));
		TestEqual(TEXT("code"), Error.Code, FString(AVCSErrorCode::AgentUnavailable));
	}
	{
		FFakeAgent Agent({});
		const std::atomic<bool> bCancel(true);
		TestFalse(TEXT("a cancelled call"), FAVCSAgentClient(Agent.Environment()).Call(
			TEXT("sync.run"), MakeShared<FJsonObject>(), Result, Error, nullptr, &bCancel));
		TestEqual(TEXT("code"), Error.Code, FString(AVCSErrorCode::Cancelled));
	}
	{
		FAVCSAgentEnvironment Nobody;
		Nobody.PipeName = TEXT("\\\\.\\pipe\\avcs-test-nobody");
		Nobody.bNoAutostart = true;
		TestFalse(TEXT("no agent"), FAVCSAgentClient(Nobody).Call(
			TEXT("status.get"), MakeShared<FJsonObject>(), Result, Error));
		TestEqual(TEXT("code"), Error.Code, FString(AVCSErrorCode::AgentUnavailable));
	}
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientHelloTest, "AVCS.AgentClient.Hello", AVCS_TEST_FLAGS)

bool FAVCSClientHelloTest::RunTest(const FString& Parameters)
{
	// Needs a running agent (06 §10).
	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	if (!TestTrue(TEXT("agent.hello"), FAVCSAgentClient().Hello(Result, Error)))
	{
		AddError(Error.Code + TEXT(": ") + Error.Message);
		return false;
	}
	TestEqual(TEXT("protocol"), static_cast<int32>(Result->GetNumberField(TEXT("protocol"))), 1);
	AddInfo(TEXT("agent ") + Result->GetStringField(TEXT("agent_version")));
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientEventsTest, "AVCS.AgentClient.Protocol.Events", AVCS_TEST_FLAGS)

bool FAVCSClientEventsTest::RunTest(const FString& Parameters)
{
	FFakeAgent Agent({
		TEXT("{\"id\":\"1\",\"result\":{}}"),
		TEXT("{\"event\":\"workspace_changed\",\"data\":{\"workspace_id\":\"other\",\"paths\":[\"x\"],\"reason\":\"locks\"}}"),
		TEXT("{\"event\":\"workspace_changed\",\"data\":{\"workspace_id\":\"w1\",\"paths\":[\"Content/Дом.uasset\"],\"reason\":\"locks\"}}"),
		TEXT("{\"event\":\"workspace_info\",\"data\":{\"id\":\"w1\",\"incoming_count\":4}}")});
	FAVCSWorkspaceInfo Workspace;
	Workspace.Id = TEXT("w1");
	Workspace.RootPath = TEXT("C:/P");
	{
		FAVCSEventListener Listener(Agent.Environment(), Workspace);
		TArray<FString> Paths;
		bool bAll = false;
		int32 Incoming = 0;
		const double Deadline = FPlatformTime::Seconds() + 5.0;
		while (Incoming == 0 && FPlatformTime::Seconds() < Deadline)
		{
			const FAVCSEventListener::FChanges Changes = Listener.Take();
			Paths.Append(Changes.Paths);
			bAll |= Changes.bAll;
			Incoming = Changes.Info.IsSet() ? Changes.Info->IncomingCount : 0;
			FPlatformProcess::Sleep(0.01f);
		}
		TestEqual(TEXT("the counters"), Incoming, 4);
		TestTrue(TEXT("everything is asked again after subscribing"), bAll);
		TestTrue(TEXT("the files of this copy, absolute"), Paths == TArray<FString>{TEXT("C:/P/Content/Дом.uasset")});
	}
	// The listener has stopped and closed the connection.
	TestTrue(TEXT("the request"), Agent.Request().Contains(TEXT("\"method\":\"events.subscribe\",\"params\":{\"workspace_ids\":[\"w1\"]}")));
	return true;
}

// M14: a missing agent is started. Runs only when AVCS_TEST_INSTALL_DIR names a
// folder with avcs-agent.exe and AVCS_PIPE_NAME a pipe that nobody serves yet;
// AVCS_NO_AUTOSTART=1 keeps the started agent away from the registry.
IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSClientStartsTheAgentTest, "AVCS.AgentClient.Autostart", AVCS_TEST_FLAGS)

bool FAVCSClientStartsTheAgentTest::RunTest(const FString& Parameters)
{
	const FString InstallDir = FPlatformMisc::GetEnvironmentVariable(TEXT("AVCS_TEST_INSTALL_DIR"));
	if (InstallDir.IsEmpty())
	{
		AddInfo(TEXT("skipped: AVCS_TEST_INSTALL_DIR is not set"));
		return true;
	}
	FAVCSAgentEnvironment Environment = FAVCSAgentEnvironment::FromSystem();
	Environment.InstallDir = InstallDir;
	Environment.bNoAutostart = false;

	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	const double Start = FPlatformTime::Seconds();
	if (!TestTrue(TEXT("the call starts the agent"), FAVCSAgentClient(Environment).Hello(Result, Error)))
	{
		AddError(Error.Code + TEXT(": ") + Error.Message);
		return false;
	}
	const double Seconds = FPlatformTime::Seconds() - Start;
	TestTrue(TEXT("within 10 seconds"), Seconds < 10.0);
	AddInfo(FString::Printf(TEXT("started in %.1f s, pid %d"), Seconds, static_cast<int32>(Result->GetNumberField(TEXT("pid")))));
	return true;
}

#endif
