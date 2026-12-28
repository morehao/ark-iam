package memberfilter

import (
	"testing"

	"github.com/morehao/ark-iam/contract/directory"
)

func TestAndCollapsesSingleAndZero(t *testing.T) {
	one := PhoneEquals("+8613800000000")
	if And(one) != one {
		t.Fatalf("And with one condition must return it directly")
	}
	empty := And()
	if empty == nil || len(empty.And) != 0 || empty.Phone != nil {
		t.Fatalf("And() must yield an empty member filter node")
	}
	both := And(PhoneEquals("p"), StatusIs(directory.MemberStatusActive))
	if both == nil || len(both.And) != 2 {
		t.Fatalf("And with 2 children: %+v", both)
	}
}

func TestOrAndNotAndLeaves(t *testing.T) {
	or := Or(NamePrefix("张"), NamePrefix("李"))
	if or == nil || len(or.Or) != 2 {
		t.Fatalf("or: %+v", or)
	}
	not := Not(HasRole("r1"))
	if not == nil || not.Not == nil || not.Not.Role == nil || len(not.Not.Role.RoleIDs) != 1 {
		t.Fatalf("not: %+v", not)
	}
	d := InDepartmentSubtree("d1")
	if d == nil || d.Department == nil || d.Department.Scope != directory.DepartmentScopeSubtree {
		t.Fatalf("department: %+v", d)
	}
}
