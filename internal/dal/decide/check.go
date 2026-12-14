package decide

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func Check(ctx context.Context, client Client) (Result, error) {
	questions := map[string]Question{"check": {Type: TypeNoul, Instructions: "Is the color blue?"}}
	result, err := client.Ask(ctx, jsontext.Value(`{"color":"blue"}`), questions)
	if err != nil {
		return Result{}, err
	}
	answer := result.Answers["check"].Noul
	if answer == nil || *answer < 0 || *answer > 1 {
		return Result{}, ErrAnswer
	}
	return result, context.Cause(ctx)
}

func (v Vendor) CheckKey(ctx context.Context, key string) error {
	if v.ID == auth.WorkersAI {
		if _, _, err := auth.ParseWorkersAIKey(key); err != nil {
			return auth.ErrInvalidWorkersAIKey
		}
	}
	client := NewDecisions(DecisionsConfig{
		Model: v.ID + "/" + v.Model,
		Token: func(context.Context) (string, error) { return key, nil },
	})
	_, err := Check(ctx, client)
	switch {
	case err == nil:
		return nil
	case key == "":
		return errors.New("No key supplied, sign in with /login " + v.ID)
	case errors.Is(err, ErrSignIn):
		return errors.New("Credential rejected, sign in again with /login " + v.ID)
	default:
		return errors.New("Could not check the " + v.Label + " key. Try again with /login " + v.ID)
	}
}
