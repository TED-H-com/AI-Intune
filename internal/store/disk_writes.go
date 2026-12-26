package store

func diskWritesDisabled() error {
	return operatorError(OperatorCodeDiskWritesDisabled, "Disk changes are off, so start the Hub with --disk-ops-v2-writes, then review again.")
}
