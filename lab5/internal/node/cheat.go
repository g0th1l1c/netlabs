package node

import (
	"fmt"
	p "snakes/internal/protocol"
)

const cheatCode = "DEIDAROCHKA"

func (n *Node) validateBlast(sender, target int32) error {
	s := n.s
	if !s.leaving.IsZero() {
		return fmt.Errorf("передача управления уже началась")
	}
	if sender == target {
		return fmt.Errorf("выберите соперника")
	}
	victim := player(s.state, target)
	if victim == nil {
		return fmt.Errorf("соперник уже вышел из игры")
	}
	if victim.Status != p.Playing {
		return fmt.Errorf("у соперника нет живой змейки")
	}
	return nil
}

func (n *Node) detonate(sender, target int32) error {
	if err := n.validateBlast(sender, target); err != nil {
		return err
	}
	changed, err := n.s.engine.SetStatus(target, p.Viewing)
	if err != nil {
		return err
	}
	n.publishState(changed)
	return nil
}
