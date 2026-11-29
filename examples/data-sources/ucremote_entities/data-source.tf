data "ucremote_entities" "players" {
  entity_type = "media_player"
}

output "player_commands" {
  value = { for e in data.ucremote_entities.players.entities : e.entity_id => concat(e.entity_commands, e.simple_commands) }
}
