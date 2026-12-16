package types

import "time"

// LookupTimeout bounds Gateway database statements and API key service calls.
const LookupTimeout = 5 * time.Second
