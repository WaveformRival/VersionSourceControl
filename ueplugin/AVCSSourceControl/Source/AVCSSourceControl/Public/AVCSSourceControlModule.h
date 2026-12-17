// The module of the AVCS revision control provider.

#pragma once

#include "Modules/ModuleInterface.h"
#include "Templates/UniquePtr.h"

class FAVCSSourceControlProvider;

class FAVCSSourceControlModule : public IModuleInterface
{
public:
	FAVCSSourceControlModule();
	virtual ~FAVCSSourceControlModule() override;

	virtual void StartupModule() override;
	virtual void ShutdownModule() override;

private:
	/** Behind a pointer, so that the public header does not show the provider. */
	TUniquePtr<FAVCSSourceControlProvider> Provider;
};
