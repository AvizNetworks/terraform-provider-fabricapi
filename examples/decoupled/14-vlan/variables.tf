variable "device_ip" {
  type        = string
  description = "Management IP of the switch, as Fabric Manager knows it."
}

variable "vlan_id" {
  type        = number
  default     = 100
  description = "VLAN ID, 1 to 4094."
}

variable "trunk_ports" {
  type        = list(string)
  default     = []
  description = "Tagged member ports, named as the switch names them (Ethernet1 / PortChannel10 on SONiC, Ethernet1 / Port-Channel10 on EOS, swp1 / bond1 on Cumulus). A bare number is the front panel port of that number."
}

variable "access_ports" {
  type        = list(string)
  default     = []
  description = "Untagged member ports."
}

variable "exclusive" {
  type        = bool
  default     = false
  description = "Treat the port lists as the complete member lists and remove any other member."
}
