#include "SAVCSSourceControlSettings.h"

#include "AVCSSourceControlProvider.h"
#include "HAL/PlatformProcess.h"
#include "SourceControlOperations.h"
#include "Widgets/Input/SButton.h"
#include "Widgets/SBoxPanel.h"
#include "Widgets/Text/STextBlock.h"

#if PLATFORM_WINDOWS
#include "Windows/WindowsPlatformMisc.h"
#include "Windows/AllowWindowsPlatformTypes.h"
#include "Windows/WindowsHWrapper.h"
#include "Windows/HideWindowsPlatformTypes.h"
#endif

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

void SAVCSSourceControlSettings::Construct(const FArguments& InArgs, FAVCSSourceControlProvider& InProvider)
{
	Provider = &InProvider;
	ChildSlot
	.Padding(4.0f)
	[
		SNew(SVerticalBox)
		+ SVerticalBox::Slot().AutoHeight()
		[
			SNew(STextBlock)
			.AutoWrapText(true)
			.Text(this, &SAVCSSourceControlSettings::GetText)
		]
		+ SVerticalBox::Slot().AutoHeight().Padding(0.0f, 8.0f, 0.0f, 0.0f)
		[
			SNew(SHorizontalBox)
			+ SHorizontalBox::Slot().AutoWidth()
			[
				SNew(SButton)
				.Text(LOCTEXT("OpenDesktop", "Открыть AVCS Desktop"))
				.OnClicked_Lambda([]()
				{
					FString InstallDir;
#if PLATFORM_WINDOWS
					FWindowsPlatformMisc::QueryRegKey(HKEY_CURRENT_USER, TEXT("Software\\AVCS"), TEXT("InstallDir"), InstallDir);
#endif
					if (!InstallDir.IsEmpty())
					{
						FProcHandle Process = FPlatformProcess::CreateProc(*(InstallDir / TEXT("avcs-desktop.exe")),
							TEXT(""), true, false, false, nullptr, 0, nullptr, nullptr);
						FPlatformProcess::CloseProc(Process);
					}
					return FReply::Handled();
				})
			]
			+ SHorizontalBox::Slot().AutoWidth().Padding(8.0f, 0.0f, 0.0f, 0.0f)
			[
				SNew(SButton)
				.Text(LOCTEXT("Reconnect", "Повторить подключение"))
				.OnClicked_Lambda([this]()
				{
					Provider->ISourceControlProvider::Execute(ISourceControlOperation::Create<FConnect>(),
						EConcurrency::Asynchronous);
					return FReply::Handled();
				})
			]
		]
	];
}

FText SAVCSSourceControlSettings::GetText() const
{
	return Provider->GetStatusText();
}

#undef LOCTEXT_NAMESPACE
