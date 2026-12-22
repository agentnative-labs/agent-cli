package agent

// providerName is the config name of the provider of the run's model, or "" when the
// model does not resolve.
func (r *run) providerName() string {
	m, err := r.Config.ResolveModel(r.modelRef())
	if err != nil {
		return ""
	}
	return m.ProviderName
}
