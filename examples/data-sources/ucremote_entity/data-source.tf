data "ucremote_entity" "avr" {
  entity_id = var.avr_id
}

output "avr_sources" {
  # Empty with has_source_list = false for drivers that accept free text.
  value = data.ucremote_entity.avr.source_list
}
