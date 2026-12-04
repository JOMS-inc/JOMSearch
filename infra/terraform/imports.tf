# The app VM and its network were created by hand with the az CLI before we
# used Terraform. These blocks adopted them into the state on 2026-12-04
# without changing anything in Azure (the plan showed 0 to change/destroy).
# They are kept as a record; on later runs they are no-ops.
import {
  to = azurerm_resource_group.main
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts"
}
import {
  to = azurerm_virtual_network.main
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/virtualNetworks/gutsVNET"
}
import {
  to = azurerm_subnet.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/virtualNetworks/gutsVNET/subnets/gutsSubnet"
}
import {
  to = azurerm_network_security_group.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/networkSecurityGroups/gutsNSG"
}
import {
  to = azurerm_public_ip.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/publicIPAddresses/gutsPublicIP"
}
import {
  to = azurerm_network_interface.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/networkInterfaces/gutsVMNic"
}
import {
  to = azurerm_network_interface_security_group_association.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/networkInterfaces/gutsVMNic|/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Network/networkSecurityGroups/gutsNSG"
}
import {
  to = azurerm_linux_virtual_machine.app
  id = "/subscriptions/4368d78a-46e5-4e20-88a9-3bca91ad6264/resourceGroups/guts/providers/Microsoft.Compute/virtualMachines/guts"
}
