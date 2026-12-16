package workspace

// WithoutWatch makes the registry behave as on a network drive.
func WithoutWatch(o RegistryOptions) RegistryOptions {
	o.watch = func(string, int, watchSink) (func(), error) { return nil, errRemoteDrive }
	return o
}

// WithFailingWatch makes a watcher that ends with an error when fail receives
// and cannot be started again; stopped receives when it is stopped.
func WithFailingWatch(o RegistryOptions, fail <-chan error, stopped chan<- struct{}) RegistryOptions {
	started := false
	o.watch = func(_ string, _ int, sink watchSink) (func(), error) {
		if started {
			return nil, errRemoteDrive
		}
		started = true
		quit := make(chan struct{})
		go func() {
			select {
			case err := <-fail:
				sink.failed(err)
			case <-quit:
			}
		}()
		return func() { close(quit); stopped <- struct{}{} }, nil
	}
	return o
}
