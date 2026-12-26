package experts

// PersonaSources shares the cutoff used by AnswerPersona. Only original
// excerpts may be shown before the model has finished its answer.
func (s *Service) PersonaSources(ctx Ctx, id uint, question string, onlyEpisodeID uint) ([]ChatSource, error) {
	return s.ChatSources(ctx, id, question, "", onlyEpisodeID, chatBefore(question))
}
