using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;

namespace LinkLAN.Desktop;

internal static class MouseChecks
{
    static void Check(bool condition, string message)
    {
        if (!condition) throw new InvalidOperationException(message);
    }

    static TreeViewItem Row(ItemsControl parent, NodeVM node) =>
        parent.ItemContainerGenerator.ContainerFromItem(node) as TreeViewItem
            ?? throw new InvalidOperationException($"Tree row missing: {node.Key}");

    // Exercise the real preview tree, but inspect the requested action without dispatching it.
    public static void Run(MainShell shell)
    {
        var vm = shell.VM;
        var network = vm.Networks[0];
        var first = network.Children[1];
        var second = network.Children[2]; // Same display name, different device.
        var root = Row(shell.Tree, network);
        var header = root.Template.FindName("PART_Header", root);
        var arrow = root.Template.FindName("Expand", root);
        var card = root.Template.FindName("Card", root);
        var a = Row(root, first);
        var b = Row(root, second);
        var left = a.Template.FindName("PART_Header", a);
        var right = b.Template.FindName("PART_Header", b);
        var focus = Keyboard.FocusedElement;
        var selection = vm.SelectedNode;
        bool saved = vm.Expanded.TryGetValue(network.Id, out bool original);
        bool expanded = network.Expanded;
        try
        {
            Check(MainShell.NodeAt(card) == null && MainShell.NodeAt(header) == network &&
                MainShell.NodeAt(left) == first && MainShell.NodeAt(right) == second, "incorrect tree hit target");
            Check(shell.PressTreeRow(left, MouseButton.Left, 1).Activate == null && vm.SelectedNode == first,
                "single click did not select the computer");
            Check(shell.PressTreeRow(left, MouseButton.Left, 2).Activate == first,
                "double click missed the selected computer");
            shell.PressTreeRow(left, MouseButton.Left, 1);
            Check(shell.PressTreeRow(right, MouseButton.Left, 2).Activate == null && vm.SelectedNode == second,
                "two different rows triggered a double click");
            Check(!shell.PressTreeRow(left, MouseButton.Right, 1).Handled && vm.SelectedNode == first &&
                a.IsSelected && !b.IsSelected, "right click did not retarget the menu");
            first.Expanded = true;
            first.Expanded = false;
            Check(network.Expanded == expanded && vm.Expanded.TryGetValue(network.Id, out var value) == saved &&
                value == original, "a computer overwrote the network's saved expansion");

            Check(!shell.PressTreeRow(arrow, MouseButton.Left, 1).Handled && network.Expanded == expanded,
                "the expander would toggle twice");
            Check(!shell.PressTreeRow(header, MouseButton.Right, 1).Handled && vm.SelectedNode == network &&
                network.Expanded == expanded, "right click changed network expansion");
            var press = shell.PressTreeRow(header, MouseButton.Left, 1);
            Check(press.Handled && press.Activate == null && !network.Expanded && !vm.Expanded[network.Id],
                "one click on the header did not collapse and save the network");
            Check(shell.PressTreeRow(header, MouseButton.Left, 2).Handled && !network.Expanded,
                "second click toggled the same header again");
            var expand = shell.Context(network).Items.OfType<MenuItem>()
                .Single(item => Equals(item.Header, vm.L["Развернуть сеть"]));
            expand.RaiseEvent(new RoutedEventArgs(MenuItem.ClickEvent));
            Check(network.Expanded && vm.Expanded[network.Id], "context menu failed to expand and save the network");
        }
        finally
        {
            network.Expanded = expanded;
            if (saved) vm.Expanded[network.Id] = original;
            else vm.Expanded.Remove(network.Id);
            if (focus != null) Keyboard.Focus(focus);
            else Keyboard.ClearFocus();
            if (vm.SelectedNode is { } current && current != selection) current.Selected = false;
            if (selection != null) selection.Selected = true;
            shell.Tree.UpdateLayout();
        }
    }
}
