// The settings of AVCS in the window of Revision Control. A placeholder: the
// state of the agent and of the working copy comes with the connection.

#pragma once

#include "Widgets/SCompoundWidget.h"

class SAVCSSourceControlSettings : public SCompoundWidget
{
public:
	SLATE_BEGIN_ARGS(SAVCSSourceControlSettings) {}
	SLATE_END_ARGS()

	void Construct(const FArguments& InArgs);
};
