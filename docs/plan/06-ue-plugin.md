# 06. Плагин Unreal Engine `AVCSSourceControl`

## 1. Версии, сборка, поставка

- Поддерживаются **UE 5.5, 5.6, 5.7, 5.8**, только Win64. Разработка ведётся на **5.8**.
- Код один на все версии, различия закрываются `#if` по `ENGINE_MINOR_VERSION` (`#include "Runtime/Launch/Resources/Version.h"`).
- Порядок работы с версиями:
  1. Реализовать и отладить на 5.8 по заголовкам 5.8.
  2. Собрать под 5.7, 5.6, 5.5.
  3. Защитить `#if` **только** то, что не компилируется.
  4. Каждое расхождение записать в `DECISIONS.md` (таблица «UE API differences»).
- Сборка: `scripts/build-plugin.ps1 -UE 5.8` вызывает
  `"<EngineDir>\Engine\Build\BatchFiles\RunUAT.bat" BuildPlugin -Plugin="<repo>\ueplugin\AVCSSourceControl\AVCSSourceControl.uplugin" -Package="<repo>\dist\ueplugin\UE_5.8\AVCSSourceControl" -TargetPlatforms=Win64`.
  `EngineDir` берётся из параметра или из `LauncherInstalled.dat` (05 §11).
- Установщик кладёт собранные версии в `<InstallDir>\ueplugin\UE_5.x\AVCSSourceControl\`, а Desktop ставит их в движок или в проект (05 §11).
- **Обязательно изучить перед реализацией** (только как образец, код копировать нельзя, кроме MIT-кода с указанием в `ThirdPartyNotices.txt`):
  - заголовки движка: `Engine/Source/Developer/SourceControl/Public/ISourceControlProvider.h`, `ISourceControlState.h`, `ISourceControlRevision.h`, `SourceControlOperations.h`, `ISourceControlModule.h`;
  - провайдеры движка: `Engine/Plugins/Developer/PerforceSourceControl`, `Engine/Plugins/Developer/PlasticSourceControl` (Unity Version Control);
  - `ProjectBorealis/UEGitPlugin` (MIT) — эталон архитектуры «команда → воркер → UpdateStates»;
  - `Engine/Source/Editor/SourceControlWindows/Private/SourceControlWindows.cpp` — как редактор вызывает Sync и Check In и перезагружает пакеты.

## 2. Файлы плагина

```
ueplugin/AVCSSourceControl/
├── AVCSSourceControl.uplugin
├── Resources/Icon128.png
└── Source/AVCSSourceControl/
    ├── AVCSSourceControl.Build.cs
    ├── Public/AVCSSourceControlModule.h
    └── Private/
        ├── AVCSSourceControlModule.cpp
        ├── AVCSSourceControlProvider.h/.cpp
        ├── AVCSSourceControlState.h/.cpp
        ├── AVCSSourceControlRevision.h/.cpp
        ├── AVCSSourceControlCommand.h/.cpp
        ├── IAVCSSourceControlWorker.h
        ├── AVCSSourceControlOperations.h/.cpp   # все воркеры
        ├── AVCSAgentClient.h/.cpp               # Named Pipe + JSON
        ├── AVCSEventListener.h/.cpp             # поток подписки на события
        ├── AVCSTypes.h                          # FAVCSFileStatus, FAVCSWorkspaceInfo, FAVCSRevisionData, FAVCSError
        ├── AVCSJson.h/.cpp                      # разбор JSON агента в структуры
        └── SAVCSSourceControlSettings.h/.cpp    # Slate-виджет настроек
```

### 2.1. `AVCSSourceControl.uplugin`
```json
{
  "FileVersion": 3,
  "Version": 1,
  "VersionName": "1.0.0",
  "FriendlyName": "AVCS Revision Control",
  "Description": "Revision Control provider for AVCS (ArchViz Version Control System).",
  "Category": "Source Control",
  "CreatedBy": "AVCS",
  "CanContainContent": false,
  "EnabledByDefault": true,
  "Installed": true,
  "Modules": [
    { "Name": "AVCSSourceControl", "Type": "Editor", "LoadingPhase": "Default", "PlatformAllowList": [ "Win64" ] }
  ]
}
```
`VersionName` совпадает с версией продукта и подставляется скриптом сборки.

### 2.2. `AVCSSourceControl.Build.cs`
```csharp
using UnrealBuildTool;
public class AVCSSourceControl : ModuleRules
{
    public AVCSSourceControl(ReadOnlyTargetRules Target) : base(Target)
    {
        PCHUsage = PCHUsageMode.UseExplicitOrSharedPCHs;
        PrivateDependencyModuleNames.AddRange(new string[] {
            "Core", "CoreUObject", "Engine", "Slate", "SlateCore", "InputCore",
            "SourceControl", "Json", "Projects", "ToolMenus", "UnrealEd", "AssetRegistry"
        });
    }
}
```

## 3. Архитектура

```
Редактор UE ──Execute(op, files)──► FAVCSSourceControlProvider
                                         │ создаёт FAVCSSourceControlCommand{op, files, worker, op_id}
                                         ▼
                                GThreadPool / AddQueuedWork
                                         │ worker->Execute(cmd)  [фоновый поток]
                                         │   └─ FAVCSAgentClient::Call(...) ──Named Pipe──► avcs-agent
                                         ▼
                      Tick() [игровой поток]: cmd.bExecuteProcessed?
                                         │ worker->UpdateStates() → кеш состояний
                                         │ OnSourceControlStateChanged.Broadcast()
                                         ▼ cmd.OperationCompleteDelegate.Execute(op, result)
```

### 3.1. `FAVCSSourceControlModule`
- `StartupModule()`:
  1. Зарегистрировать фабрики воркеров в провайдере (`Provider.RegisterWorker("CheckOut", FGetAVCSWorker::CreateStatic(&CreateWorker<FAVCSCheckOutWorker>))` и т. д. для всех из §5).
  2. `IModularFeatures::Get().RegisterModularFeature("SourceControl", &Provider)`.
- `ShutdownModule()`: `Provider.Close()`, затем `UnregisterModularFeature("SourceControl", &Provider)`.

### 3.2. `FAVCSSourceControlCommand : IQueuedWork`
Поля:
- `TSharedRef<ISourceControlOperation, ESPMode::ThreadSafe> Operation`;
- `TSharedRef<IAVCSSourceControlWorker, ESPMode::ThreadSafe> Worker`;
- `TArray<FString> Files` (абсолютные, нормализованные);
- `FSourceControlOperationComplete OperationCompleteDelegate`;
- `EConcurrency::Type Concurrency`;
- `FString OpId` (UUID, `FGuid::NewGuid().ToString(EGuidFormats::DigitsWithHyphensLower)`);
- `std::atomic<bool> bExecuteProcessed`, `std::atomic<bool> bCancelled`;
- `bool bCommandSuccessful`;
- `FSourceControlResultInfo ResultInfo` (`InfoMessages`, `ErrorMessages`);
- `FCriticalSection ProgressLock`, `FText ProgressText` — обновляется из кадров прогресса.
`DoThreadedWork()` вызывает `Worker->Execute(*this)` и ставит `bExecuteProcessed = true`. `Abandon()` ставит `bCancelled` и `bExecuteProcessed`.

### 3.3. `IAVCSSourceControlWorker`
```cpp
class IAVCSSourceControlWorker {
public:
    virtual ~IAVCSSourceControlWorker() = default;
    virtual FName GetName() const = 0;
    virtual bool Execute(FAVCSSourceControlCommand& InCommand) = 0;  // фоновый поток; только агент и парсинг
    virtual bool UpdateStates() const = 0;                          // игровой поток; обновить кеш, вернуть «что-то изменилось»
};
```
Результат воркер хранит в своих полях (например, `TArray<FAVCSFileStatus> States`, `TMap<FString, TArray<FAVCSRevisionData>> Histories`).

### 3.4. Выполнение в провайдере
- `Execute(...)`:
  1. Если `!IsEnabled()` или нет фабрики для `Operation->GetName()`, вернуть `ECommandResult::Failed` с записью в лог.
  2. Пути привести к абсолютным: `SourceControlHelpers::AbsoluteFilenames(InFiles)` и `FPaths::NormalizeFilename`.
  3. Операции, кроме `Connect`, без подключения (`!bConnected`) не подключаются синхронно сами. Редактор всё время шлёт асинхронный `UpdateStatus` (`FSourceControlModule::Tick` не смотрит на `IsAvailable()`), и синхронный `Connect` на каждую операцию вешает редактор, если агент упал или завис.
     - Подключение идёт в фоне: асинхронная команда `Connect` без делегата, одна на все ждущие операции. Её ошибки не пишутся в Message Log, их текст виден в статусе провайдера (`GetStatusText`).
     - После неудачного подключения следующее фоновое начинается не раньше чем через 30 секунд. Явный `Connect` (окно входа, кнопка «Повторить подключение», `Init(true)`) выполняется всегда.
     - Асинхронная операция ждёт фоновый `Connect` в очереди и запускается после него. Если подключиться не удалось, она завершается `Failed` с текстом ошибки подключения и без записи в Message Log. Во время 30-секундной паузы она завершается так же, сразу.
     - Синхронная операция ждёт фоновый `Connect` в диалоге прогресса с кнопкой отмены. Отмена прекращает ожидание (`Cancelled`), а подключение продолжается в фоне. Если подключиться не удалось или идёт пауза — `Failed`, ошибка пишется в Message Log.
  4. `Synchronous`: `IssueCommand` (в пул), затем цикл ожидания на игровом потоке с `FScopedSourceControlProgress Progress(Text, FSimpleDelegate::CreateLambda(...отмена...))`. Внутри цикла `Tick()`, `Progress.Tick()`, `FPlatformProcess::Sleep(0.01f)`. После завершения — финальный `Tick()`, вернуть `Succeeded` или `Failed`.
  5. `Asynchronous`: поставить в очередь и вернуть `ECommandResult::Succeeded`. Результат придёт через делегат из `Tick()`.
- `Tick()` (игровой поток): для каждой команды с `bExecuteProcessed`:
  1. `Worker->UpdateStates()`; если `true`, вызвать `OnSourceControlStateChanged.Broadcast()`;
  2. вывести `ResultInfo` в `FMessageLog("SourceControl")` (ошибки — `Error`, информация — `Info`);
  3. вызвать делегат и удалить команду.
  Затем обработать очередь событий из `FAVCSEventListener` (§8). Раз в 10 секунд в фоне выполнить `workspace.info`, чтобы обновить статусную строку и счётчики.
- `CanCancelOperation` возвращает `true` для `Sync` и `CheckIn`. `CancelOperation` находит команду и в фоне (`Async(EAsyncExecution::ThreadPool, …)`) вызывает агент `ops.cancel {op_id}`.
- `Close()`: остановить слушатель событий, отменить и дождаться активных команд (до 5 секунд), завершить `Failed` операции, ждущие подключения, очистить кеш, `bConnected = false`.

## 4. Методы `ISourceControlProvider`

Набор и сигнатуры виртуальных методов сверяются с заголовком **каждой** версии UE. Ниже — поведение.

| Метод | Реализация |
|---|---|
| `Init(bool bForceConnection)` / `Init(EInitFlags)` → `FInitResult` (по версии) | Пометить инициализацию. Если просят подключиться — синхронный `Connect` |
| `Close()` | §3.4 |
| `GetName()` | `static const FName Name("AVCS"); return Name;` |
| `GetStatusText()` | Многострочный текст: «Агент: подключён», «Сервер: https://vcs:7443 (ivan)», «Репозиторий: villa-sochi, ветка: main», «Рабочая копия: D:\Projects\Villa», «Входящих изменений: 3, локальных: 5». Для ошибок — их текст |
| `GetStatus()` | `TMap<EStatus, FString>`: заполнить те значения `EStatus`, что есть в версии движка (`Enabled`, `Connected`, `User`, `Repository`, `Branch`, `WorkspacePath`, `PluginVersion`, `Remote`) |
| `IsEnabled()` | `true` |
| `IsAvailable()` | `bConnected` |
| `QueryStateBranchConfig` | `false` |
| `RegisterStateBranches`, `GetStateBranchIndex`, `GetStateBranchAtIndex` | Ничего не делать / `INDEX_NONE` / `false` |
| `GetState(Files, OutState, CacheUsage)` | `ForceUpdate` → синхронный `UpdateStatus` по этим файлам. Затем для каждого файла взять состояние из кеша или создать «неизвестное» и положить в кеш. Вернуть `Succeeded` |
| `GetState(Changelists…)` | `ECommandResult::Failed` |
| `GetCachedStateByPredicate` | Перебор кеша |
| `RegisterSourceControlStateChanged_Handle` / `Unregister…` | Мультикаст-делегат |
| `CanExecuteOperation` | `true` для операций из §5 |
| `UsesLocalReadOnlyState()` | `WorkspaceInfo.enforce_readonly` |
| `UsesChangelists()` | `false` |
| `UsesUncontrolledChangelists()` | `false` |
| `UsesCheckout()` | `true` |
| `UsesFileRevisions()` | `true` |
| `UsesSnapshots()` | `false` |
| `AllowsDiffAgainstDepot()` | `true` |
| `UsesSoftRevertOnDelete()` (если есть) | Подобрать по тесту M12 (`08-testing.md`). Начальное значение `false` |
| `IsAtLatestRevision()` | `bConnected ? TOptional<bool>(Info.incoming_count == 0) : TOptional<bool>()` |
| `GetNumLocalChanges()` | `TOptional<int>(Info.change_count)` |
| `HasChangesToSync()` / `HasChangesToCheckIn()` (если есть) | `incoming_count > 0` / `change_count > 0` |
| `GetLabels`, `GetChangelists` | Пусто |
| `MakeSettingsWidget()` | `SNew(SAVCSSourceControlSettings)` (§9) |
| `TryToDownloadFileFromBackgroundThread` | `false` |
| `Login`, `SwitchWorkspace`, `Create` (если виртуальные с реализацией по умолчанию) | Не переопределять |

## 5. Операции → агент

Названия операций — `Operation->GetName()` (`FName`).

| Операция | Воркер `Execute()` (фоновый поток) | `UpdateStates()` |
|---|---|---|
| `Connect` | `EnsureAgentRunning()` → `agent.hello {client:"ue-plugin"}` → `workspace.find {path: FPaths::ConvertRelativePathToFull(FPaths::ProjectDir())}` → результат `WorkspaceInfo`. При ошибке `FConnect::SetErrorText` с понятным текстом (§10) | Сохранить `Info`, `bConnected = true`, запустить слушатель событий |
| `UpdateStatus` | `status.get {workspace_id, paths: Files или [ProjectDir], recursive: true, only_interesting: Op->ShouldGetOpenedOnly(), include_history: Op->ShouldUpdateHistory(), history_limit: 100}` | Обновить или создать состояния в кеше |
| `CheckOut` | `locks.acquire {paths: Files}`, затем `status.get` по ним | Кеш |
| `CheckIn` | `commit.create {paths: Files, message: Op->GetDescription().ToString(), keep_locks: (KeepCheckedOut ? Files : []), op_id}`, затем `status.get`. `Op->SetSuccessMessage(LOCTEXT(…"Коммит #{0} отправлен"…))` | Кеш |
| `MarkForAdd` | Файлы с `local == excluded` → `changes.include`. Остальные новые файлы уже `added`, ничего не делать | Кеш |
| `Delete` | Для каждого файла по кешу: если `lock` чужой → ошибка `LOCKED_BY_OTHER`. Иначе удалить файл через `IFileManager::Get().Delete(*File, false, true, true)` (даже read-only), затем `workspace.refresh {paths}` и `status.get` | Кеш |
| `Revert` | `changes.revert {paths, delete_added: false, release_locks: true, op_id}`, затем `status.get` | Кеш |
| `Sync` | `sync.run {paths: Files (пусто = вся копия), to_commit: (если у FSync задана ревизия "#N" — число N), op_id}`. `failed` с `FILE_IN_USE` → `ResultInfo.ErrorMessages` (§10) | Кеш + перезагрузка пакетов (§7) |
| `Copy` | Ничего не делать, успех. История переноса восстанавливается при коммите (04 §6.3 п. 5) | — |
| `Resolve` | `conflicts.resolve {paths, resolution: "mine", op_id}` | Кеш |

Флаг `KeepCheckedOut` у `FCheckIn` берётся из метода, который есть в данной версии UE (например, `GetKeepCheckedOut()`); если его нет, считать `false`.
Все ответы агента с `error` превращаются в `ResultInfo.ErrorMessages.Add(FText::FromString(Message))`, и `bCommandSuccessful = false`.
Кадры прогресса агента записываются в `Command.ProgressText` под `ProgressLock` и показываются в `FScopedSourceControlProgress`.

## 6. Состояние файла (`FAVCSSourceControlState`)

Источник — `FAVCSFileStatus` (зеркало `FileStatus` из 04 §5.3) и `TArray<TSharedRef<FAVCSSourceControlRevision, ESPMode::ThreadSafe>> History` (новые впереди). Обозначения: `L = local`, `R = remote`, `K = lockable`, `Lk = lock`.

| Метод `ISourceControlState` | Значение |
|---|---|
| `GetFilename()` | Абсолютный путь в формате UE (прямые слэши) |
| `GetTimeStamp()` | Время получения статуса |
| `GetHistorySize` / `GetHistoryItem(i)` / `FindHistoryRevision(int)` / `FindHistoryRevision(FString)` | По `History`; номер ревизии = `commit_id`, строковая ревизия = `"#<id>"` |
| `GetCurrentRevision()` | Ревизия с `commit_id == have_commit`, иначе `nullptr` |
| `GetBaseRevForMerge()` | Для конфликта — ревизия `have_commit`, иначе `nullptr` |
| `GetResolveInfo()` | Для конфликта: `BaseFile = RemoteFile = путь`, `BaseRevision = "#have_commit"`, `RemoteRevision = "#server_commit"` |
| `IsCurrent()` | `R ∈ {current, none}` |
| `IsSourceControlled()` | `tracked || L == added` |
| `IsAdded()` | `L == added` |
| `IsDeleted()` | `L == deleted` |
| `IsIgnored()` | `L ∈ {ignored, excluded}` |
| `IsModified()` | `L ∈ {modified, added, deleted, conflicted}` |
| `IsConflicted()` | `L == conflicted` |
| `IsCheckedOut()` | `K ? (Lk && Lk.is_mine) : (L == modified)` |
| `IsCheckedOutOther(FString* Who)` | `Lk && !Lk.is_mine`; `*Who = "<owner_name> (<host_name>)"` |
| `IsCheckedOutInOtherBranch`, `IsModifiedInOtherBranch`, `IsCheckedOutOrModifiedInOtherBranch` | `false` |
| `GetCheckedOutBranches`, `GetOtherUserBranchCheckedOuts`, `GetOtherBranchHeadModification` | Пусто / `false` |
| `CanCheckout()` | `K && tracked && !Lk && R == current && L != deleted` |
| `CanCheckIn()` | `L ∈ {modified, added, deleted} && R ∈ {current, none} && !(Lk && !Lk.is_mine)` |
| `CanEdit()` | `!K || !enforce_readonly || (Lk && Lk.is_mine) || L == added || L == modified` |
| `CanAdd()` | `L == excluded` |
| `CanDelete()` | `(tracked \|\| L == added) && L != deleted && !(Lk && !Lk.is_mine)` |
| `CanRevert()` | `L ∈ {modified, added, deleted, conflicted} || (Lk && Lk.is_mine)` |
| `IsUnknown()` | Статус ещё не получен или `R == unknown && !tracked` |
| `IsLocal()` (если есть) | `!tracked` |
| `GetWarningText()` (если есть) | Чужая блокировка: «Заблокирован: Иван Петров (PC-07)». Устарел: «Не последняя версия: у вас #120, на сервере #124» |
| `GetStatusText()` (если есть) | Короткое описание состояния |
| `GetCheckInIdentifier()` | `nullptr` |
| `GetDisplayName()` / `GetDisplayTooltip()` | По приоритету ниже, через `LOCTEXT` |
| `GetIcon()` / `GetIconName()` / `GetSmallIconName()` | По приоритету ниже |

Приоритет иконки и названия (первое подходящее):
1. `conflicted` — «Конфликт»;
2. чужая блокировка — «Заблокирован другим пользователем»;
3. `R ∈ {outdated, deleted_on_server}` — «Не последняя версия»;
4. своя блокировка — «Заблокирован вами»;
5. `added` — «Новый»;
6. `deleted` — «Удалён»;
7. `modified` — «Изменён»;
8. остальное — без иконки.
Имена иконок (`RevisionControl.CheckedOut`, `RevisionControl.CheckedOutByOtherUser`, `RevisionControl.NotAtHeadRevision`, `RevisionControl.OpenForAdd`, `RevisionControl.MarkedForDelete`, `RevisionControl.Conflicted`, `RevisionControl.ModifiedLocally` и т. п.) **копируются из провайдеров движка той же версии**. Если какого-то имени нет в стиле `FRevisionControlStyleManager`, берётся ближайшее существующее, и замена записывается в `DECISIONS.md`.

Кеш: `TMap<FString, TSharedRef<FAVCSSourceControlState, ESPMode::ThreadSafe>> StateCache`, доступ **только с игрового потока**. Сравнение ключей `FString` в UE по умолчанию не учитывает регистр, это нам и нужно.

## 7. История, Diff, Sync и перезагрузка пакетов

### 7.1. `FAVCSSourceControlRevision : ISourceControlRevision`
| Метод | Значение |
|---|---|
| `GetFilename()` | Абсолютный путь файла |
| `GetRevisionNumber()` | `commit_id` |
| `GetRevision()` | `"#<commit_id>"` |
| `GetDescription()` | Сообщение коммита |
| `GetUserName()` | `author_name` |
| `GetClientSpec()` | `""` |
| `GetAction()` | `add` → `"add"`, `modify` → `"edit"`, `delete` → `"delete"`, при `moved_from` → `"branch"` |
| `GetBranchSource()` | `nullptr` |
| `GetDate()` | `created_at` (UTC) |
| `GetCheckInIdentifier()` | `commit_id` |
| `GetFileSize()` | `size` |
| `GetAnnotated(...)` | `false` |
| `Get(FString& InOutFilename, EConcurrency::Type)` | Если `InOutFilename` пуст: `FPaths::ConvertRelativePathToFull(FPaths::DiffDir()) / FString::Printf(TEXT("TempFile-%d-%s"), CommitId, *FPaths::GetCleanFilename(Filename))`. Если файл уже есть, вернуть `true`. Иначе синхронно вызвать `files.export_revision {path, commit_id, dest_path: InOutFilename}` (на игровом потоке допускается, как у Perforce; при `Asynchronous` — так же синхронно). При ошибке вернуть `false` |

Так работают стандартные «История ревизий» и «Diff Against Depot»: редактор сам загружает временный пакет из `Saved/Diff/` и показывает diff ассетов и Blueprint.

### 7.2. Sync и пакеты
1. Если Sync запущен из UI редактора (Content Browser → Revision Control → Sync, тулбар «Sync Latest»), выгрузку и перезагрузку пакетов делает код редактора. Воркер выполняет только `sync.run`.
2. Проверить тестами M7 и M8 (`08-testing.md`), что после Sync изменённые ассеты и открытый уровень обновляются в редакторе. Если какой-то сценарий не обновляет пакеты, в `UpdateStates()` воркера Sync нужно:
   - для каждого скачанного файла получить имя пакета (`FPackageName::TryConvertFilenameToLongPackageName`);
   - найти загруженные пакеты (`FindPackage`);
   - вызвать `UPackageTools::ReloadPackages(Packages)`, повторяя логику `SourceControlWindows.cpp` для данной версии движка.
3. Файлы, которые агент не смог заменить (`FILE_IN_USE`), выводятся одной ошибкой: «Не удалось обновить N файлов: они открыты в редакторе. Закройте уровень или ассеты и повторите Sync» и список путей.

## 8. Обновления в реальном времени (`FAVCSEventListener : FRunnable`)
- После успешного `Connect` запускается поток, который открывает отдельное соединение и вызывает `events.subscribe {workspace_ids: [Info.id]}`. Затем он в цикле читает кадры. Чтение с перекрытием (overlapped) и таймаутом 500 мс, чтобы проверять флаг остановки.
- На `workspace_changed` с `paths` поток кладёт пути в потокобезопасную очередь (`TQueue<FString, EQueueMode::Mpsc>`). На `paths: null` он ставит флаг «обновить всё закешированное».
- На `workspace_info` поток сохраняет новые счётчики под `FCriticalSection`.
- `Provider.Tick()` раз в 1 секунду забирает накопленные пути, оставляет те, что есть в кеше, и запускает асинхронный `UpdateStatus` по ним (пакетами по 2000). Флаг «обновить всё» даёт `UpdateStatus` по всем ключам кеша.
- При обрыве соединения поток переподключается раз в 3 секунды.
- Результат: в Content Browser сразу видно «Заблокирован: Иван», «Не последняя версия» и т. д.

## 9. Виджет настроек `SAVCSSourceControlSettings`
Показывает: состояние агента (запущен / не найден), версию агента, рабочую копию (`root_path`), сервер и пользователя, репозиторий и ветку, соединение. Кнопки:
- «Открыть AVCS Desktop» — запустить `<InstallDir>\avcs-desktop.exe`;
- «Повторить подключение».
Если рабочая копия не найдена: «Папка проекта не подключена к AVCS. Откройте AVCS Desktop → “Добавить рабочую копию” → “Подключить существующую папку”».

## 10. Клиент агента (`FAVCSAgentClient`)
- **Endpoint**: прочитать `%LOCALAPPDATA%\AVCS\agent-endpoint.json` (`FPlatformMisc::GetEnvironmentVariable(TEXT("LOCALAPPDATA"))`, `FFileHelper::LoadFileToString`, `FJsonSerializer`) → поле `pipe`.
- **Запуск агента** (`EnsureAgentRunning`): если файла нет или pipe не открывается:
  1. прочитать `InstallDir` из `HKCU\Software\AVCS` (`FWindowsPlatformMisc::QueryRegKey(HKEY_CURRENT_USER, TEXT("Software\\AVCS"), TEXT("InstallDir"), Value)`);
  2. `FPlatformProcess::CreateProc(*(InstallDir / TEXT("avcs-agent.exe")), TEXT(""), true, true, true, nullptr, 0, nullptr, nullptr)`;
  3. ждать pipe до 10 секунд (опрос каждые 200 мс).
  Нет `InstallDir` → ошибка «AVCS не установлен на этом компьютере».
- **Вызов**:
  ```cpp
  bool Call(const FString& Method, const TSharedRef<FJsonObject>& Params,
            TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError,
            TFunction<void(const TSharedPtr<FJsonObject>&)> OnProgress = nullptr,
            const std::atomic<bool>* CancelFlag = nullptr, float TimeoutSec = 60.f);
  ```
  1. `CreateFileW(pipe, GENERIC_READ|GENERIC_WRITE, 0, nullptr, OPEN_EXISTING, FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS, nullptr)`. Флаги SQOS не дают серверу pipe действовать от имени пользователя UE: пока агент не запущен, имя pipe может занять чужой процесс. Go-клиенты (go-winio `DialPipeContext`) подключаются так же. При `ERROR_PIPE_BUSY` → `WaitNamedPipeW(pipe, 2000)` и повтор (до 3 раз).
  2. Запрос `{"id":"1","method":…,"params":…}` сериализуется в condensed JSON (`TJsonWriterFactory<TCHAR, TCondensedJsonPrintPolicy<TCHAR>>`) и переводится в UTF-8 (`FTCHARToUTF8`). Записывается кадр `[uint32 LE длина][байты]`.
  3. Чтение кадров: overlapped `ReadFile` и `WaitForSingleObject(Event, 500)` в цикле. В каждой итерации проверяются `CancelFlag` и таймаут. Для длинных операций (`sync.run`, `commit.create`, `changes.revert`, `conflicts.resolve`, `files.export_revision`) общий таймаут не ставится (0), они отменяются через `ops.cancel`.
  4. Кадр с `progress` → `OnProgress`. Кадр с `result` или `error` завершает вызов.
  5. Закрыть handle.
  Каждый вызов открывает своё соединение, поэтому метод потокобезопасен.
- Ошибки транспорта переводятся в `FAVCSError{Code="AGENT_UNAVAILABLE"}` с текстом «Нет связи с агентом AVCS».
- Код pipe лежит под `#if PLATFORM_WINDOWS` с `#include "Windows/AllowWindowsPlatformTypes.h"` и `HideWindowsPlatformTypes.h`.

## 11. Тексты ошибок для пользователя (`LOCTEXT`)
| Код агента | Текст |
|---|---|
| `WORKSPACE_NOT_FOUND` | Папка проекта не подключена к AVCS. Подключите её в AVCS Desktop |
| `AUTH_REQUIRED` | Требуется вход. Откройте AVCS Desktop и войдите |
| `SERVER_UNREACHABLE` | Нет связи с сервером AVCS. Работа с локальными файлами продолжается |
| `NOT_AT_HEAD` | Сначала получите последнюю версию файла (Sync), затем возьмите блокировку |
| `LOCKED_BY_OTHER` | Файл заблокирован: {owner} ({host}) |
| `OUT_OF_DATE` | На сервере есть более новые версии этих файлов. Выполните Sync |
| `CONFLICTS_PRESENT` | Есть конфликты. Разрешите их в AVCS Desktop |
| `WORKSPACE_BUSY` | AVCS выполняет другую операцию ({kind}). Повторите позже |
| `FILE_IN_USE` | Файлы заняты другим процессом |
| прочие | `message` из ответа агента |
