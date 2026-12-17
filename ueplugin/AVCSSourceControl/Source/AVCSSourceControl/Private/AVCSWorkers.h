// The workers of the operations (06 §5).

#pragma once

class FAVCSSourceControlProvider;

/** Registers the factories of all workers in the provider. */
void AVCSRegisterWorkers(FAVCSSourceControlProvider& Provider);
