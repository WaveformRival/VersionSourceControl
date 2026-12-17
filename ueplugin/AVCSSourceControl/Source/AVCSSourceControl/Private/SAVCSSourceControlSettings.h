// The settings of AVCS in the window of Revision Control (06 §9).

#pragma once

#include "Widgets/SCompoundWidget.h"

class FAVCSSourceControlProvider;

class SAVCSSourceControlSettings : public SCompoundWidget
{
public:
	SLATE_BEGIN_ARGS(SAVCSSourceControlSettings) {}
	SLATE_END_ARGS()

	/** The provider outlives the widget: both belong to the module. */
	void Construct(const FArguments& InArgs, FAVCSSourceControlProvider& InProvider);

private:
	FText GetText() const;

	FAVCSSourceControlProvider* Provider = nullptr;
};
