enum StaffRole {
  waiter('Waiter', 500),
  cashier('Cashier', 1500),
  manager('Manager', 5000),
  owner('Owner', 10000);

  const StaffRole(this.label, this.discountLimitBps);

  final String label;
  final int discountLimitBps;
}

enum PaymentMethod {
  cash('Cash'),
  upi('UPI'),
  card('Card');

  const PaymentMethod(this.label);

  final String label;

  String get wireValue => name.toUpperCase();
}

class PosCatalogItem {
  const PosCatalogItem({
    required this.id,
    required this.category,
    required this.name,
    required this.pricePaise,
    required this.gstRateBps,
  });

  final String id;
  final String category;
  final String name;
  final int pricePaise;
  final int gstRateBps;
}

class PosCartLine {
  const PosCartLine({required this.item, required this.quantity});

  final PosCatalogItem item;
  final int quantity;

  int get subtotalPaise => item.pricePaise * quantity;

  PosCartLine copyWith({int? quantity}) {
    return PosCartLine(item: item, quantity: quantity ?? this.quantity);
  }
}

class PosTotals {
  const PosTotals({
    required this.subtotalPaise,
    required this.discountPaise,
    required this.gstPaise,
    required this.totalPaise,
  });

  final int subtotalPaise;
  final int discountPaise;
  final int gstPaise;
  final int totalPaise;
}

class DiscountCheck {
  const DiscountCheck.allowed() : message = null;

  const DiscountCheck.denied(this.message);

  final String? message;

  bool get isAllowed => message == null;
}

class LocalDiscountPolicy {
  const LocalDiscountPolicy();

  DiscountCheck validate({
    required StaffRole role,
    required int subtotalPaise,
    required int discountPaise,
    required String reason,
  }) {
    if (discountPaise <= 0) {
      return const DiscountCheck.allowed();
    }
    if (reason.trim().isEmpty) {
      return const DiscountCheck.denied('Discount reason is required.');
    }
    final maxPaise = (subtotalPaise * role.discountLimitBps / 10000).floor();
    if (discountPaise > maxPaise) {
      return DiscountCheck.denied(
        '${role.label} discount limit is ${role.discountLimitBps ~/ 100}%.',
      );
    }
    return const DiscountCheck.allowed();
  }
}

PosTotals calculateTotals(
  Iterable<PosCartLine> lines, {
  int discountPaise = 0,
}) {
  final normalizedDiscount = discountPaise < 0 ? 0 : discountPaise;
  final subtotal = lines.fold<int>(
    0,
    (total, line) => total + line.subtotalPaise,
  );
  final appliedDiscount = normalizedDiscount > subtotal
      ? subtotal
      : normalizedDiscount;
  final taxableSubtotal = subtotal - appliedDiscount;
  final gst = subtotal == 0
      ? 0
      : lines.fold<int>(0, (total, line) {
          final weightedSubtotal =
              (line.subtotalPaise * taxableSubtotal / subtotal).round();
          return total +
              (weightedSubtotal * line.item.gstRateBps / 10000).round();
        });

  return PosTotals(
    subtotalPaise: subtotal,
    discountPaise: appliedDiscount,
    gstPaise: gst,
    totalPaise: taxableSubtotal + gst,
  );
}

String formatPaise(int paise) {
  final value = paise / 100;
  return 'Rs ${value.toStringAsFixed(2)}';
}

const demoCatalog = <PosCatalogItem>[
  PosCatalogItem(
    id: 'masala-tea',
    category: 'Beverages',
    name: 'Masala tea',
    pricePaise: 5000,
    gstRateBps: 500,
  ),
  PosCatalogItem(
    id: 'filter-coffee',
    category: 'Beverages',
    name: 'Filter coffee',
    pricePaise: 6500,
    gstRateBps: 500,
  ),
  PosCatalogItem(
    id: 'idli',
    category: 'Breakfast',
    name: 'Idli plate',
    pricePaise: 9000,
    gstRateBps: 500,
  ),
  PosCatalogItem(
    id: 'dosa',
    category: 'Breakfast',
    name: 'Ghee dosa',
    pricePaise: 14000,
    gstRateBps: 500,
  ),
  PosCatalogItem(
    id: 'thali',
    category: 'Meals',
    name: 'Lunch thali',
    pricePaise: 24000,
    gstRateBps: 500,
  ),
  PosCatalogItem(
    id: 'paneer-biryani',
    category: 'Meals',
    name: 'Paneer biryani',
    pricePaise: 28000,
    gstRateBps: 500,
  ),
];
