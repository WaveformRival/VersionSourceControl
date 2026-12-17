// The workers of the operations (06 §5): Connect and UpdateStatus.

#pragma once

class FAVCSSourceControlProvider;

/** Registers the factories of all workers in the provider. */
void AVCSRegisterWorkers(FAVCSSourceControlProvider& Provider);
