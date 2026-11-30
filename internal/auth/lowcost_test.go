package auth

// Cheap hashing keeps the test suite fast; production parameters are covered
// by TestProductionParametersAreStrong.
func init() { argonMemory, argonTime = 1024, 1 }
