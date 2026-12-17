#include "SAVCSSourceControlSettings.h"

#include "Widgets/Text/STextBlock.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

void SAVCSSourceControlSettings::Construct(const FArguments& InArgs)
{
	ChildSlot
	.Padding(4.0f)
	[
		SNew(STextBlock)
		.AutoWrapText(true)
		.Text(LOCTEXT("SettingsPlaceholder", "Подключение к AVCS появится в следующей версии плагина."))
	];
}

#undef LOCTEXT_NAMESPACE
