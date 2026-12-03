package main

import (
	"reflect"
	"testing"
)

func TestSingleNumber(t *testing.T) {
	cases := []struct {
		name string
		nums []int
		want int
	}{
		{"示例", []int{4, 1, 2, 1, 4}, 2},
		{"只有一个元素", []int{7}, 7},
		{"含负数", []int{-1, -1, 3}, 3},
		{"含零", []int{0, 1, 1}, 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := singleNumber(c.nums); got != c.want {
				t.Errorf("singleNumber(%v) = %d，期望 %d", c.nums, got, c.want)
			}
		})
	}
}

func TestIsPalindrome(t *testing.T) {
	cases := []struct {
		name string
		x    int
		want bool
	}{
		{"121 是回文", 121, true},
		{"负数不是回文", -121, false},
		{"10 不是回文", 10, false},
		{"0 是回文", 0, true},
		{"1221 是回文", 1221, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isPalindrome(c.x); got != c.want {
				t.Errorf("isPalindrome(%d) = %v，期望 %v", c.x, got, c.want)
			}
		})
	}
}

func TestCheckValidParentheses(t *testing.T) {
	cases := []struct {
		s    string
		want bool
	}{
		{"([])", true},
		{"()[]{}", true},
		{"(]", false},
		{"([)]", false},
		{"(", false},
		{")", false},
		{"", true},
	}

	for _, c := range cases {
		if got := checkValidParentheses(c.s); got != c.want {
			t.Errorf("checkValidParentheses(%q) = %v，期望 %v", c.s, got, c.want)
		}
	}
}

func TestFindLongestPrefix(t *testing.T) {
	cases := []struct {
		name  string
		words []string
		want  string
	}{
		{"示例", []string{"flower", "flow", "flown"}, "flow"},
		{"没有公共前缀", []string{"dog", "racecar", "car"}, ""},
		{"只有一个单词", []string{"abc"}, "abc"},
		{"空切片", []string{}, ""},
		{"有短单词", []string{"ab", "a"}, "a"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := findLongestPrefix(c.words); got != c.want {
				t.Errorf("findLongestPrefix(%v) = %q，期望 %q", c.words, got, c.want)
			}
		})
	}
}

func TestPlusOne(t *testing.T) {
	cases := []struct {
		name   string
		digits []int
		want   []int
	}{
		{"普通加一", []int{1, 2, 3}, []int{1, 2, 4}},
		{"连续进位", []int{9, 9}, []int{1, 0, 0}},
		{"单个 9", []int{9}, []int{1, 0}},
		{"不需要进位", []int{4, 5, 6}, []int{4, 5, 7}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := plusOne(c.digits)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("plusOne(%v) = %v，期望 %v", c.digits, got, c.want)
			}
		})
	}
}

func TestRemoveDuplicatesFromSortedArray(t *testing.T) {
	cases := []struct {
		name   string
		nums   []int
		wantN  int
		wantOK []int // 前 wantN 个去重后的值
	}{
		{"有重复", []int{1, 1, 2}, 2, []int{1, 2}},
		{"无重复", []int{1, 2, 3}, 3, []int{1, 2, 3}},
		{"多个重复", []int{0, 0, 1, 1, 1, 2, 2, 3}, 4, []int{0, 1, 2, 3}},
		{"空数组", []int{}, 0, []int{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotN := removeDuplicatesFromSortedArray(c.nums)
			if gotN != c.wantN {
				t.Fatalf("返回长度 = %d，期望 %d", gotN, c.wantN)
			}
			got := append([]int(nil), c.nums[:gotN]...)
			if len(c.wantOK) > 0 && !reflect.DeepEqual(got, c.wantOK) {
				t.Errorf("去重后前 %d 个 = %v，期望 %v", gotN, got, c.wantOK)
			}
		})
	}
}

func TestMergeIntervals(t *testing.T) {
	cases := []struct {
		name      string
		intervals [][]int
		want      [][]int
	}{
		{"示例", [][]int{{1, 3}, {2, 6}, {8, 10}, {15, 18}}, [][]int{{1, 6}, {8, 10}, {15, 18}}},
		{"全部重叠", [][]int{{1, 4}, {2, 5}, {3, 6}}, [][]int{{1, 6}}},
		{"包含关系", [][]int{{1, 10}, {2, 3}}, [][]int{{1, 10}}},
		{"空切片", [][]int{}, [][]int{}},
		{"单个区间", [][]int{{5, 7}}, [][]int{{5, 7}}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 深拷贝，避免 sort 改动测试用例本身
			input := make([][]int, len(c.intervals))
			for i := range c.intervals {
				input[i] = append([]int(nil), c.intervals[i]...)
			}
			got := mergeIntervals(input)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("mergeIntervals(%v) = %v，期望 %v", c.intervals, got, c.want)
			}
		})
	}
}

func TestTwoSum(t *testing.T) {
	cases := []struct {
		name   string
		nums   []int
		target int
		want   []int
	}{
		{"示例", []int{1, 2, 3, 4, 5}, 4, []int{0, 2}},
		{"后两个", []int{2, 7, 11, 15}, 9, []int{0, 1}},
		{"无解", []int{1, 2}, 10, nil},
		{"重复值", []int{3, 3}, 6, []int{0, 1}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := twoSum(c.nums, c.target)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("twoSum(%v, %d) = %v，期望 %v", c.nums, c.target, got, c.want)
			}
		})
	}
}
