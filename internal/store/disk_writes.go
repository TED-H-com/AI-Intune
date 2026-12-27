package store

func diskWritesDisabled() error {
	return operatorError(OperatorCodeDiskWritesDisabled, "Disk changes are off on this Hub.")
}
