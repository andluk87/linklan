using System.Globalization;
using System.Windows;
using System.Windows.Data;
using System.Windows.Markup;
using System.Windows.Media;
using Microsoft.Win32;

namespace LinkLAN.Desktop;

public sealed class InverseVisibilityConverter : IValueConverter
{
    public object Convert(object value, Type targetType, object parameter, CultureInfo culture) =>
        value is true ? Visibility.Collapsed : Visibility.Visible;
    public object ConvertBack(object value, Type targetType, object parameter, CultureInfo culture) => throw new NotSupportedException();
}

public sealed class SignalColorConverter : IValueConverter
{
    public object Convert(object value, Type targetType, object parameter, CultureInfo culture)
    {
        int level = value is int n ? n : 0;
        int bar = int.TryParse(parameter?.ToString(), out int i) ? i : 1;
        string key = level < bar ? "Neutral" : level == 1 ? "Bad" : level == 2 ? "Warning" : "Good";
        return Application.Current.Resources[key];
    }
    public object ConvertBack(object value, Type targetType, object parameter, CultureInfo culture) => throw new NotSupportedException();
}

public static class Appearance
{
    static bool? light;
    public static bool IsLight => light ?? true;
    public static void Load()
    {
        foreach (var file in new[] { "Theme.xaml", "DialogStyles.xaml" })
            Application.Current.Resources.MergedDictionaries.Add((ResourceDictionary)XamlReader.Parse(Resource.Text(file)));
        Apply("light", true);
    }

    // One entry per role keeps newly opened windows and live theme changes in sync.
    static readonly (string Key, string Light, string Dark)[] Palette =
    [
        ("Background",     "#D9E8F6", "#0D1420"),
        ("Panel",          "#FFFFFF", "#252D3D"),
        ("Caption",        "#FFFFFF", "#252D3D"),
        ("CaptionIdle",    "#FFFFFF", "#172331"),
        ("TitleShadow",    "#CEDDE8", "#020912"),
        ("Frame",          "#D3DEE8", "#2B3547"),
        ("Brand",          "#08BFD9", "#08BEDC"),
        ("BrandEnd",       "#5E7586", "#5D7587"),
        ("CaptionGlyph",   "#121212", "#F8F9FB"),
        ("Input",          "#FFFFFF", "#2B4F76"),
        ("InputBorder",    "#B7D9F0", "#354457"),
        ("Sidebar",        "#FFFFFF", "#172331"),
        ("NavSelection",   "#B8DDFB", "#386EA5"),
        ("NavIcon",        "#3CC6DF", "#4CCCE0"),
        ("RadioFill",      "#F9FAFB", "#0D1420"),
        ("RadioEdge",      "#B3DFF7", "#00BDD1"),
        ("RadioDot",       "#5ACBDF", "#08B3D4"),
        ("IdleTab",        "#C6DFEE", "#1B2635"),
        ("GroupBorder",    "#ACC9DB", "#01060B"),
        ("Action",         "#168DA9", "#366EA5"),
        ("Text",           "#263F51", "#FAFBFC"),
        ("Muted",          "#5E7586", "#9CAFC0"),
        ("Accent",         "#27BDCF", "#00BDD1"),
        ("Name",           "#359FB1", "#3CA7BC"),
        ("Badge",          "#43C4DF", "#398F9E"),
        ("PowerRim",       "#DCEAF5", "#6B7686"),
        ("PowerEdge",      "#F7FDFF", "#D7F3F9"),
        ("Selection",      "#B6DCFD", "#2B5278"),
        ("Inactive",       "#D5D5D5", "#384757"),
        ("Hover",          "#DEEEFC", "#2E3D4D"),
        ("Arrow",          "#607382", "#F5F7FA"),
        ("Menu",           "#FBFBFB", "#2B3C4F"),
        ("MenuBorder",     "#C6D9E8", "#28394B"),
        ("MenuSelection",  "#B3DFFF", "#396FA6"),
        ("MenuRule",       "#A6A6A6", "#172737"),
        ("Neutral",        "#C5CBCF", "#5E6975"),
        ("Good",           "#13B421", "#08B91B"),
        ("Warning",        "#DAA10F", "#E5BD39"),
        ("Bad",            "#BE392F", "#FF876A")
    ];

    public static bool Apply(string mode, bool force = false)
    {
        bool current = mode != "dark";
        if (mode == "auto")
        {
            try
            {
                using var key = Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize");
                current = key?.GetValue("AppsUseLightTheme") is not int v || v != 0;
            }
            catch { current = true; }
        }
        if (light == current && !force) return false;
        light = current;
        static Color Parse(string hex) => (Color)ColorConverter.ConvertFromString(hex);
        static void Set(string key, Brush brush)
        {
            brush.Freeze();
            Application.Current.Resources[key] = brush;
        }
        foreach (var entry in Palette)
            Set(entry.Key, new SolidColorBrush(Parse(current ? entry.Light : entry.Dark)));
        Set("PowerOn", new RadialGradientBrush(Parse(current ? "#8DE8F2" : "#51D6EF"), Parse(current ? "#47C4DF" : "#1C9FB9")));
        Set("PowerOff", new RadialGradientBrush(Parse(current ? "#CAD7DD" : "#8596A7"), Parse(current ? "#879EA9" : "#516578")));
        return true;
    }
}
