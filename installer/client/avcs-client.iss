; The installer of the client (docs/plan/07-security-deploy.md §6).
; Built by scripts/build-installer.ps1, which defines Version, Notices, UE55..UE58
; for the plugins it has, and UserGuide, the PDF of docs/user/user-guide.md.
#define Root "..\.."
#ifndef Version
  #define Version "0.0.0-dev"
#endif
#define WebView2Client "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
#define RunKey "Software\Microsoft\Windows\CurrentVersion\Run"

[Setup]
AppId={{7B0C2F4E-5D1A-4C8B-9E63-2A4F81D0C5B7}
AppName=AVCS
AppVersion={#Version}
AppVerName=AVCS {#Version}
AppPublisher=AVCS
PrivilegesRequired=lowest
DefaultDirName={localappdata}\Programs\AVCS
; One folder for everybody: the uninstaller removes what is in it.
DisableDirPage=yes
DisableProgramGroupPage=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
OutputDir={#Root}\dist\installer
OutputBaseFilename=avcs-client-setup-{#Version}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
LicenseFile={#Root}\LICENSE.txt
SetupIconFile={#Root}\desktop\build\windows\icon.ico
UninstallDisplayIcon={app}\avcs-desktop.exe
; The agent and Desktop are stopped by [Code].
CloseApplications=no

[Languages]
Name: "ru"; MessagesFile: "compiler:Languages\Russian.isl"

[Tasks]
Name: "autostart"; Description: "Запускать при входе в Windows"
Name: "desktopicon"; Description: "Создать ярлык на рабочем столе"; Flags: unchecked

[InstallDelete]
; The plugins of the previous version go away as a whole.
Type: filesandordirs; Name: "{app}\ueplugin"

[Files]
Source: "{#Root}\dist\avcs-agent.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Root}\desktop\bin\avcs-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
#ifdef UE55
Source: "{#Root}\dist\ueplugin\UE_5.5\AVCSSourceControl\*"; DestDir: "{app}\ueplugin\UE_5.5\AVCSSourceControl"; Excludes: "*.pdb"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif
#ifdef UE56
Source: "{#Root}\dist\ueplugin\UE_5.6\AVCSSourceControl\*"; DestDir: "{app}\ueplugin\UE_5.6\AVCSSourceControl"; Excludes: "*.pdb"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif
#ifdef UE57
Source: "{#Root}\dist\ueplugin\UE_5.7\AVCSSourceControl\*"; DestDir: "{app}\ueplugin\UE_5.7\AVCSSourceControl"; Excludes: "*.pdb"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif
#ifdef UE58
Source: "{#Root}\dist\ueplugin\UE_5.8\AVCSSourceControl\*"; DestDir: "{app}\ueplugin\UE_5.8\AVCSSourceControl"; Excludes: "*.pdb"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif
Source: "{#Root}\LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Notices}"; DestDir: "{app}"; DestName: "ThirdPartyNotices.txt"; Flags: ignoreversion
#ifdef UserGuide
Source: "{#UserGuide}"; DestDir: "{app}\docs"; DestName: "user-guide.pdf"; Flags: ignoreversion
#endif
Source: "redist\MicrosoftEdgeWebview2Setup.exe"; DestDir: "{tmp}"; Flags: deleteafterinstall; Check: NeedsWebView2

[Registry]
Root: HKCU; Subkey: "Software\AVCS"; ValueType: string; ValueName: "InstallDir"; ValueData: "{app}"; Flags: uninsdeletekey
Root: HKCU; Subkey: "Software\AVCS"; ValueType: string; ValueName: "Version"; ValueData: "{#Version}"
; The agent moves this into its settings, else its default would turn the
; autostart on again.
Root: HKCU; Subkey: "Software\AVCS"; ValueType: dword; ValueName: "Autostart"; ValueData: "{code:AutostartChoice}"
Root: HKCU; Subkey: "{#RunKey}"; ValueType: string; ValueName: "AVCSAgent"; ValueData: """{app}\avcs-agent.exe"""; Tasks: autostart
Root: HKCU; Subkey: "{#RunKey}"; ValueType: none; ValueName: "AVCSAgent"; Flags: deletevalue; Tasks: not autostart

[Icons]
Name: "{userprograms}\AVCS Desktop"; Filename: "{app}\avcs-desktop.exe"
Name: "{userdesktop}\AVCS Desktop"; Filename: "{app}\avcs-desktop.exe"; Tasks: desktopicon

[Run]
Filename: "{tmp}\MicrosoftEdgeWebview2Setup.exe"; Parameters: "/silent /install"; StatusMsg: "Установка Microsoft Edge WebView2..."; Check: NeedsWebView2
Filename: "{app}\avcs-agent.exe"; Flags: nowait
Filename: "{app}\avcs-desktop.exe"; Description: "Запустить AVCS Desktop"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
Type: filesandordirs; Name: "{app}\ueplugin"
Type: filesandordirs; Name: "{app}\docs"
Type: dirifempty; Name: "{app}"

[Code]
var
  Missing: Boolean;
  TasksRestored: Boolean;

function HasVersion(Root: Integer; const Key: String): Boolean;
var
  Value: String;
begin
  Result := RegQueryStringValue(Root, Key, 'pv', Value) and (Value <> '') and (Value <> '0.0.0.0');
end;

function InitializeSetup: Boolean;
begin
  // Asked once: after the bootstrapper has run the answer would change.
  Missing := not HasVersion(HKLM32, 'SOFTWARE\{#WebView2Client}')
    and not HasVersion(HKCU, 'Software\{#WebView2Client}');
  Result := True;
end;

function NeedsWebView2: Boolean;
begin
  Result := Missing;
end;

function AutostartChoice(Param: String): String;
begin
  if WizardIsTaskSelected('autostart') then
    Result := '1'
  else
    Result := '0';
end;

// An update keeps what the user has chosen in the settings meanwhile.
procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID = wpSelectTasks) and not TasksRestored and RegValueExists(HKCU, 'Software\AVCS', 'InstallDir')
    // A choice on the command line wins.
    and (ExpandConstant('{param:TASKS|?}') = '?') and (ExpandConstant('{param:MERGETASKS|?}') = '?') then
  begin
    TasksRestored := True;
    if RegValueExists(HKCU, '{#RunKey}', 'AVCSAgent') then
      WizardSelectTasks('autostart')
    else
      WizardSelectTasks('!autostart');
  end;
end;

// Stops the agent of the installed version and closes Desktop; "" when both
// are gone.
function StopPrograms: String;
var
  Agent: String;
  Code: Integer;
begin
  Result := '';
  Agent := ExpandConstant('{app}\avcs-agent.exe');
  if FileExists(Agent) then
    if not Exec(Agent, '--shutdown', '', SW_HIDE, ewWaitUntilTerminated, Code) or (Code <> 0) then
    begin
      Result := 'Не удалось остановить агент AVCS. Дождитесь окончания операций и повторите.';
      Exit;
    end;
  // Desktop only hides its window when asked to close. A failure means it does not run.
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM avcs-desktop.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := StopPrograms;
end;

function InitializeUninstall: Boolean;
var
  Problem: String;
begin
  Problem := StopPrograms;
  Result := Problem = '';
  if not Result then
    SuppressibleMsgBox(Problem, mbError, MB_OK, IDOK);
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  // Also the value that the agent has written itself.
  if CurUninstallStep = usPostUninstall then
    RegDeleteValue(HKCU, '{#RunKey}', 'AVCSAgent');
end;
