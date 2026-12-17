#include "AVCSTypes.h"

#include "Misc/Paths.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

FText AVCSErrorText(const FAVCSError& Error)
{
	const FString& Code = Error.Code;
	const auto Detail = [&Error](const TCHAR* Name)
	{
		FString Value;
		if (Error.Details.IsValid())
		{
			Error.Details->TryGetStringField(Name, Value);
		}
		return FText::FromString(Value);
	};
	if (Code == TEXT("WORKSPACE_NOT_FOUND"))
	{
		return LOCTEXT("WorkspaceNotFound", "Папка проекта не подключена к AVCS. Подключите её в AVCS Desktop");
	}
	if (Code == TEXT("AUTH_REQUIRED"))
	{
		return LOCTEXT("AuthRequired", "Требуется вход. Откройте AVCS Desktop и войдите");
	}
	if (Code == TEXT("SERVER_UNREACHABLE"))
	{
		return LOCTEXT("ServerUnreachable", "Нет связи с сервером AVCS. Работа с локальными файлами продолжается");
	}
	if (Code == TEXT("NOT_AT_HEAD"))
	{
		return LOCTEXT("NotAtHeadError", "Сначала получите последнюю версию файла (Sync), затем возьмите блокировку");
	}
	if (Code == TEXT("LOCKED_BY_OTHER"))
	{
		// The agent names the owner in its message when the details have none.
		return Detail(TEXT("owner")).IsEmpty() ? FText::FromString(Error.Message)
			: FText::Format(LOCTEXT("LockedByOther", "Файл заблокирован: {0} ({1})"), Detail(TEXT("owner")), Detail(TEXT("host")));
	}
	if (Code == TEXT("OUT_OF_DATE"))
	{
		return LOCTEXT("OutOfDate", "На сервере есть более новые версии этих файлов. Выполните Sync");
	}
	if (Code == TEXT("CONFLICTS_PRESENT"))
	{
		return LOCTEXT("ConflictsPresent", "Есть конфликты. Разрешите их в AVCS Desktop");
	}
	if (Code == TEXT("WORKSPACE_BUSY"))
	{
		return FText::Format(LOCTEXT("WorkspaceBusy", "AVCS выполняет другую операцию ({0}). Повторите позже"), Detail(TEXT("kind")));
	}
	if (Code == TEXT("FILE_IN_USE"))
	{
		return LOCTEXT("FileInUse", "Файлы заняты другим процессом");
	}
	return FText::FromString(Error.Message);
}

FAVCSWorkspaceInfo FAVCSWorkspaceInfo::FromJson(const FJsonObject& Json)
{
	FAVCSWorkspaceInfo Info;
	Json.TryGetStringField(TEXT("id"), Info.Id);
	Json.TryGetStringField(TEXT("root_path"), Info.RootPath);
	FPaths::NormalizeDirectoryName(Info.RootPath);
	Json.TryGetStringField(TEXT("server_url"), Info.ServerUrl);
	Json.TryGetStringField(TEXT("repo"), Info.Repo);
	Json.TryGetStringField(TEXT("branch"), Info.Branch);
	Json.TryGetStringField(TEXT("user_login"), Info.UserLogin);
	Json.TryGetStringField(TEXT("connection"), Info.Connection);
	Json.TryGetNumberField(TEXT("incoming_count"), Info.IncomingCount);
	Json.TryGetNumberField(TEXT("change_count"), Info.ChangeCount);
	Json.TryGetBoolField(TEXT("enforce_readonly"), Info.bEnforceReadonly);
	return Info;
}

#undef LOCTEXT_NAMESPACE
